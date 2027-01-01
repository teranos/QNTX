{
  description = "QNTX container image";

  inputs = {
    # Pinned to a revision, not a branch, and the revision is chosen for glibc.
    #
    # This rev carries glibc 2.44, DuckDB 1.5.5 and Go 1.26. The first two are
    # load-bearing and they are not independent:
    #
    #   * libduckdb-sys generates its bindings against one DuckDB release, so the
    #     C library is not a free variable. `assert_library_version` fails the
    #     process if the linked library ever stops matching the bindings: the
    #     duckdb crate moves with this rev.
    #
    #   * libduckdb links glibc, and the deployment ships it to a box that
    #     supplies its own libc. glibc is backward compatible and not forward
    #     compatible, so the build's glibc must be no newer than the host's.
    #
    # The rev before this one, fb7944c, held glibc 2.40 and DuckDB 1.4.3 for a
    # Debian 13 host (glibc 2.41): nixpkgs went 2.40-66 -> 2.42-47 in one step
    # (190f166df, 2025-12-30), and a build past it was answered
    #   libc.so.6: version `GLIBC_ABI_GNU2_TLS' not found (required by libduckdb.so)
    # Go 1.26, which a2a-go v2.7 asks, exists only past that step too.
    # "Bump nix for the third time": the host's libc moves with this rev.
    nixpkgs.url = "github:NixOS/nixpkgs/0bb2eedc20e4739f29e8045034f2828ad7054f8f";
    # Go alone: Go 1.26, from the same rev as the pin above.
    nixpkgs-go.url = "github:NixOS/nixpkgs/0bb2eedc20e4739f29e8045034f2828ad7054f8f";
    flake-utils.url = "github:numtide/flake-utils";
    pre-commit-hooks = {
      # Use latest pre-commit-hooks compatible with nixpkgs 24.11
      url = "github:cachix/pre-commit-hooks.nix";
      inputs.nixpkgs.follows = "nixpkgs";
    };
    fenix = {
      url = "github:nix-community/fenix";
      inputs.nixpkgs.follows = "nixpkgs";
    };
    # Builds the crates' dependencies once per Cargo.lock, kept as cargo
    # artifacts, so a change to a crate compiles that crate and not tokio.
    crane.url = "github:ipetkov/crane";
    # The Postgres the Supabase free tier runs, server/parity/postgres_<version>_<rev>.
    # Nothing follows ours: it is their build, so their cache serves it.
    supabase-postgres.url = "github:supabase/postgres/e60902168c6f9b4030151d61d0fd741b52eaafd3";
  };

  # Binary cache configuration
  nixConfig = {
    extra-substituters = [ "https://qntx.cachix.org" "https://nix-postgres-artifacts.s3.amazonaws.com" ];
    extra-trusted-public-keys = [
      "qntx.cachix.org-1:sL1EkSS5871D3ycLjHzuD+/zNddU9G38HGt3qQotAtg="
      "nix-postgres-artifacts:dGZlQOvKcNEjvT7QEAJbcV6b6uk7VF/hWMjhYleiaLI="
    ];
    extra-experimental-features = [ "impure-derivations" ];
  };

  outputs = { self, nixpkgs, nixpkgs-go, flake-utils, pre-commit-hooks, fenix, crane, supabase-postgres }:
    {
      # Shared vendorHash imported from single source of truth
      rootVendorHash = import ./nix/vendor-hash.nix;
    } // (flake-utils.lib.eachDefaultSystem (system:
      let
        pkgs = nixpkgs.legacyPackages.${system};
        goPkgs = nixpkgs-go.legacyPackages.${system};
        go = goPkgs.go_1_26;

        # The DuckDB server/parity pins — matches the duckdb crate, and is built against
        # a glibc the deployment box can load. See the nixpkgs input's comment
        # for why those two facts are the same decision.
        duckdbPinned = pkgs.duckdb;

        # Rust toolchain with wasm32-unknown-unknown target for ats-wasm
        rustWasmToolchain = fenix.packages.${system}.combine [
          fenix.packages.${system}.stable.cargo
          fenix.packages.${system}.stable.rustc
          fenix.packages.${system}.targets.wasm32-unknown-unknown.stable.rust-std
        ];

        # crates.io answers 403 to the user agent Nix's fetch sends, and a
        # redirect to the tarball for any other. The same lock, the same
        # checksums, one word on the request.
        crateSources = (pkgs.callPackage
          "${nixpkgs}/pkgs/build-support/rust/import-cargo-lock.nix"
          {
            fetchurl = args: pkgs.fetchurl (args // {
              curlOptsList = [ "--user-agent" "qntx-nix" ];
            });
          }) {
          lockFile = ./Cargo.lock;
          # sacred-error is a git dependency (github.com/teranos/sacred-error,
          # the rev in Cargo.toml). Change the rev, change this hash: nix hash
          # path --sri on a `git archive` of that rev.
          outputHashes."sacred-error-0.1.0" = "sha256-yHb0turJ3i4fsLiQHEJiKwHjGFOw8bQ/Yn0YTSKoINE=";
        };

        # "i doubt we need to build ats each and every time / or laye / or the go backend"
        # The Rust derivations see only what the Rust build reads. A commit to
        # Go, web or docs leaves them as they were, and nothing is rebuilt.
        rustSrc = pkgs.lib.fileset.toSource {
          root = ./.;
          fileset = pkgs.lib.fileset.unions [
            ./Cargo.toml
            ./Cargo.lock
            ./.cargo
            ./crates
            # Read from the crates by build scripts and include_str!.
            ./internal/db/sqlite/migrations
            ./internal/db/duckdb/migrations
            ./internal/db/postgres/migrations
            ./internal/db/azuresql/migrations
            ./server/parity
            ./plugin/grpc/protocol
            ./ats/signing/testdata
          ];
        };

        # The workspace's own version. The git revision is not part of it: a
        # derivation named after the commit is a new derivation every commit.
        rustVersion = (builtins.fromTOML (builtins.readFile ./Cargo.toml)).workspace.package.version;

        # crane appends the vendor dir's config.toml to cargo's own, where the
        # relative "cargo-vendor-dir" import-cargo-lock names no longer resolves.
        # Same crates, same checksums, the directory by its full path.
        cargoVendorDir = pkgs.runCommand "qntx-cargo-vendor" { } ''
          mkdir $out
          sed 's|directory = "cargo-vendor-dir"|directory = "${crateSources}"|' \
            ${crateSources}/.cargo/config.toml > $out/config.toml
          grep -q '${crateSources}' $out/config.toml
        '';

        craneHost = (crane.mkLib pkgs).overrideToolchain (fenix.packages.${system}.combine [
          fenix.packages.${system}.stable.cargo
          fenix.packages.${system}.stable.rustc
        ]);
        craneWasm = (crane.mkLib pkgs).overrideToolchain rustWasmToolchain;

        # 「[Opus 5.6] The FFI libraries in one build: the dependencies they share」
        # are compiled once, with their features unified once, and the
        # artifacts carry over from one Cargo.lock to the next crate change.
        ffiArgs = {
          pname = "ats-ffi";
          version = rustVersion;
          src = rustSrc;
          inherit cargoVendorDir;
          cargoExtraArgs = "--locked --lib -p ats-sqlite -p ats-duckdb -p ats-postgres -p ats-azuresql -p ats-etcd -p ats-firestore --features ats-sqlite/ffi,ats-duckdb/ffi,ats-postgres/ffi,ats-azuresql/ffi,ats-etcd/ffi,ats-firestore/ffi";
          # libduckdb as server/parity pins it, matching the bindings — dynamic link, no
          # source compile. ats-postgres speaks the wire protocol itself: no libpq.
          buildInputs = [ duckdbPinned ];
          # etcd-client compiles etcd's protos in its build script, with protoc.
          nativeBuildInputs = [ pkgs.protobuf ];
          doCheck = false;
        };
        ats-ffi-deps = craneHost.buildDepsOnly ffiArgs;
        ats-ffi = craneHost.buildPackage (ffiArgs // {
          cargoArtifacts = ats-ffi-deps;
          # The shared library is .so on Linux and .dylib on Darwin; the macOS
          # build-go job failed on a .so that is never written there.
          installPhaseCommand = let so = pkgs.stdenv.hostPlatform.extensions.sharedLibrary; in ''
            mkdir -p $out/lib $out/include
            cp target/release/libats_sqlite.a target/release/libats_sqlite${so} $out/lib/
            cp target/release/libats_duckdb.a target/release/libats_duckdb${so} $out/lib/
            cp target/release/libats_postgres.a target/release/libats_postgres${so} $out/lib/
            cp target/release/libats_azuresql.a target/release/libats_azuresql${so} $out/lib/
            cp target/release/libats_etcd.a target/release/libats_etcd${so} $out/lib/
            cp target/release/libats_firestore.a target/release/libats_firestore${so} $out/lib/
            cp crates/ats-sqlite/include/storage_ffi.h $out/include/
            cp crates/ats-duckdb/include/duckdb_ffi.h $out/include/
            cp crates/ats-postgres/include/postgres_ffi.h $out/include/
            cp crates/ats-azuresql/include/azuresql_ffi.h $out/include/
            cp crates/ats-etcd/include/etcd_ffi.h $out/include/
            cp crates/ats-firestore/include/firestore_ffi.h $out/include/
          '';
        });

        # ats as a WASM module (used by Go via go:embed).
        wasmArgs = {
          pname = "ats-wasm";
          version = rustVersion;
          src = rustSrc;
          inherit cargoVendorDir;
          cargoExtraArgs = "--locked -p ats-wasm";
          CARGO_BUILD_TARGET = "wasm32-unknown-unknown";
          # wasm-ld from nixpkgs rather than the rust-lld the toolchain ships.
          # That one is dynamically linked against @rpath/libLLVM.dylib, which
          # is not in its own closure, so it aborts on darwin.
          nativeBuildInputs = [ pkgs.lld ];
          CARGO_TARGET_WASM32_UNKNOWN_UNKNOWN_LINKER = "${pkgs.lld}/bin/wasm-ld";
          doCheck = false;
        };
        ats-wasm-deps = craneWasm.buildDepsOnly wasmArgs;
        ats-wasm = craneWasm.buildPackage (wasmArgs // {
          cargoArtifacts = ats-wasm-deps;
          installPhaseCommand = ''
            mkdir -p $out/lib
            cp target/wasm32-unknown-unknown/release/ats_wasm.wasm $out/lib/ats.wasm
          '';
        });

        # Common preBuild hook for Go derivations: copy WASM module and Rust FFI libs
        goWasmPreBuild = ''
          export GOWORK=off  # Build without workspace (use go.mod only)
          cp ${ats-wasm}/lib/ats.wasm ats/wasm/ats.wasm
          mkdir -p target/release
          cp ${ats-ffi}/lib/libats_sqlite.a target/release/
          cp ${ats-ffi}/lib/libats_duckdb.a target/release/
          cp ${ats-ffi}/lib/libats_postgres.a target/release/
          cp ${ats-ffi}/lib/libats_azuresql.a target/release/
          cp ${ats-ffi}/lib/libats_etcd.a target/release/
          cp ${ats-ffi}/lib/libats_firestore.a target/release/
        '';

        # Pre-commit hooks configuration
        pre-commit-check = pre-commit-hooks.lib.${system}.run {
          src = ./.;
          hooks = {
            # Nix formatting
            nixpkgs-fmt.enable = true;

            # Rust formatting
            rustfmt.enable = true;

            # "right, this is another source of pain, the fucking wasm"
            # 「[Opus 5.5] ats.wasm is embedded at compile time (ats/wasm/engine.go), so every checkout」
            # 「[Opus 5.5] needs it as a file of its own, and a new worktree has none. git runs」
            # 「[Opus 5.5] post-checkout in a worktree it has just added: where the environment names」
            # 「[Opus 5.5] a built one in ATS_WASM, it is copied in. Without ATS_WASM nothing happens.」
            ats-wasm-into-checkout = {
              enable = true;
              name = "ats.wasm into this checkout";
              entry = toString (pkgs.writeShellScript "ats-wasm-into-checkout" ''
                if [ -z "''${ATS_WASM:-}" ] || [ -e ats/wasm/ats.wasm ]; then
                  exit 0
                fi
                if ! cp "$ATS_WASM" ats/wasm/ats.wasm || ! chmod u+w ats/wasm/ats.wasm; then
                  echo "ats.wasm was not copied from ATS_WASM=$ATS_WASM into $PWD/ats/wasm" >&2
                  exit 1
                fi
              '');
              stages = [ "post-checkout" ];
              always_run = true;
              pass_filenames = false;
            };

            # Nix container workflow verification
            verify-nix-workflows = {
              enable = true;
              name = "Verify Nix container changes";
              entry = toString (pkgs.writeShellScript "verify-nix-workflows" ''
                # commit-msg hook receives message file as $1
                COMMIT_MSG_FILE="$1"

                # Get staged workflow files
                WORKFLOWS=$(git diff --cached --name-only | grep "^\.github/workflows/.*\.yml$" || true)

                if [ -z "$WORKFLOWS" ]; then
                  exit 0
                fi

                # Check if any workflow file uses ghcr.io/teranos/qntx container
                for workflow in $WORKFLOWS; do
                  # Check file content, not diff - triggers on ANY change to workflows using Nix container
                  if [ -f "$workflow" ] && grep -q "ghcr.io/teranos/qntx" "$workflow"; then
                    # Read commit message from file
                    COMMIT_MSG=$(cat "$COMMIT_MSG_FILE" 2>/dev/null || echo "")

                    # Check for verification evidence
                    if ! echo "$COMMIT_MSG" | grep -qE "Verified: ci/flake.nix:[0-9]+"; then
                      echo "❌ REJECTED: Workflow uses the CI container without ci/flake.nix verification"
                      echo ""
                      echo "When modifying workflows that use the Nix container, you MUST:"
                      echo "  1. Read ci/flake.nix — the image ci-image.yml builds"
                      echo "  2. Check BOTH 'contents' AND 'config.Env PATH'"
                      echo "  3. Add verification to commit message"
                      echo ""
                      echo "Required format:"
                      echo "  Verified: ci/flake.nix:29 (contents has pkgs.cargo)"
                      echo "  Verified: ci/flake.nix:69 (PATH includes pkgs.cargo)"
                      exit 1
                    fi
                  fi
                done
              '');
              stages = [ "commit-msg" ];
              # Note: `files` parameter doesn't work with commit-msg hooks
              # File filtering is done inside the script via git diff --cached
              always_run = true;
            };

            # TypeScript type checking
            # TODO(#273): Disabled due to vendored d3 causing 83 module resolution errors
            # ts-typecheck = {
            #   enable = true;
            #   name = "TypeScript typecheck";
            #   entry = "${pkgs.nodePackages.typescript}/bin/tsc --project web/tsconfig.json --noEmit";
            #   files = "\\.ts$";
            #   pass_filenames = false;
            # };

            # Go hooks disabled - require network access to download modules
            # which isn't available in Nix sandbox. Use local git hooks instead.
            # gofmt.enable = true;
            # govet.enable = true;
          };
        };

        # "can't we build the client into libACP and make QNTX use it as an optional subsystem?"
        # 「[Opus 5.5] libACP's C, the subtree in libacp/, as `make libacp` builds it.」
        # 「[Opus 5.5] An ACP harness runs through it (internal/acp, build tag libacp).」
        libacp = pkgs.stdenv.mkDerivation {
          pname = "libacp";
          version = rustVersion;
          src = ./libacp;
          nativeBuildInputs = [ pkgs.pkg-config ];
          buildInputs = [ pkgs.json_c ];
          buildPhase = "make";
          installPhase = "make install PREFIX=$out";
        };

        # docs/release.md
        versionTag = let v = builtins.getEnv "VERSION_TAG"; in
          if v == "" then "dev" else v;
        qntx = (pkgs.buildGoModule.override { inherit go; }) {
          pname = "qntx";
          version = versionTag;
          src = ./.;

          # Hash of vendored Go dependencies (uses shared rootVendorHash)
          vendorHash = self.rootVendorHash;

          # sqlite3.h was for sqlite-vec's CGO bindings, which are gone; kept
          # until a build without it has run.
          # libduckdb linked by crates/ats-duckdb — Nix build, no source recompile.
          buildInputs = [ pkgs.sqlite duckdbPinned libacp pkgs.json_c ];

          preBuild = goWasmPreBuild;

          # Build tags: rustsqlite (ADR-013), qntxwasm (wazero WASM module),
          # rustduckdb (ADR-024 parquet backend via ats-duckdb + duckdbcgo).
          # rustpostgres (the postgres backend via ats-postgres + postgrescgo).
          # 「[Opus 5.6] rustazuresql (a namespace kept in Azure SQL, via ats-azuresql + azuresqlcgo).」
          # Without rustduckdb, backend = "parquet" in am.toml would validate
          # but the duckdbcgo wrapper wouldn't be compiled in.
          # 「[Opus 5.5] libacp: an ACP harness runs through libACP (internal/acp).」
          # rustetcd: the etcd window and the collected keys (ats-etcd + etcdcgo),
          # each off until am.toml names an [etcd] endpoint.
          # 「[Opus 5.6] rustfirestore: a namespace kept in Firestore (ats-firestore + firestorecgo).」
          tags = [ "rustsqlite" "qntxwasm" "rustduckdb" "rustpostgres" "rustazuresql" "libacp" "rustetcd" "rustfirestore" ];

          ldflags = [
            "-X 'github.com/teranos/QNTX/internal/version.BuildTime=nix-build'"
            "-X 'github.com/teranos/QNTX/internal/version.CommitHash=${self.rev or "dirty"}'"
            "-X 'github.com/teranos/QNTX/internal/version.VersionTag=${versionTag}'"
          ];

          # plugins/claude is qntx-claude-plugin (ADR-059): built with the node, so a
          # node is handed it as it is handed qntx, and builds nothing itself.
          subPackages = [ "cmd/qntx" "plugins/claude" ];
          postInstall = ''
            mv $out/bin/claude $out/bin/qntx-claude-plugin
          '';
        };

        # "It should be private, owned by the node's deployment repository"
        # A line naming a path this QNTX does not answer stops the node at start,
        # so it stops the build here instead.
        withTablet = tablet: qntx.overrideAttrs (old: {
          preBuild = old.preBuild + ''
            cp ${tablet} server/reach/tablet-of-reach
          '';
          checkPhase = ''
            runHook preCheck
            go test -tags "${builtins.concatStringsSep "," old.tags}" -run '^TestEveryLineNamesSomethingTheNodeAnswers$' ./server
            runHook postCheck
          '';
        });

        mkQNTXImage = arch: pkgs.dockerTools.buildLayeredImage {
          name = "ghcr.io/teranos/qntx";
          tag = "latest";
          architecture = arch;

          contents = [

            qntx

            # Go toolchain
            go # TODO: Remove - build-time only
            pkgs.git # TODO: Remove - build-time only

            # Proto compiler for proto-based builds
            pkgs.protobuf # TODO: Remove - build-time only

            # Complete Rust toolchain
            pkgs.rustc # TODO: Remove - build-time only
            pkgs.cargo # TODO: Remove - build-time only

            # Python for qntx-reduce (PyO3) plugin builds
            pkgs.python313 # TODO: Remove unless plugins need Python runtime

            # System dependencies
            pkgs.openssl # Keep - runtime SSL/TLS
            pkgs.sqlite # Keep - runtime database
            duckdbPinned # Keep - runtime database for parquet backend (ADR-024)
            pkgs.gcc # TODO: Remove - build-time only (but might be needed for CGO plugins)
            pkgs.gnumake # TODO: Remove - build-time only
            pkgs.coreutils # Keep - basic shell utilities
            pkgs.findutils # TODO: Remove - build-time only (but might be used in scripts)
            pkgs.bash # Keep - shell
            pkgs.curl # Keep - might be needed for runtime HTTP

            # CA certificates for HTTPS
            pkgs.cacert

            # System files for GitHub Actions compatibility
            pkgs.glibc
            pkgs.dockerTools.fakeNss
            (pkgs.writeTextDir "etc/os-release" "ID=nixos\n")
          ];

          extraCommands = ''
            # Create tmp directories for Go and other build tools
            mkdir -p tmp var/tmp
            chmod 1777 tmp var/tmp
          '';

          config = {
            Env = [
              "PATH=${pkgs.lib.makeBinPath [ qntx go pkgs.git pkgs.rustc pkgs.cargo pkgs.rustfmt pkgs.clippy pkgs.python313 pkgs.pkg-config pkgs.gcc pkgs.gnumake pkgs.coreutils pkgs.diffutils pkgs.findutils pkgs.bash pkgs.curl ]}"
              "PKG_CONFIG_PATH=${pkgs.lib.makeSearchPathOutput "dev" "lib/pkgconfig" [ pkgs.openssl ]}"
              "SSL_CERT_FILE=${pkgs.cacert}/etc/ssl/certs/ca-bundle.crt"
              "LD_LIBRARY_PATH=${pkgs.lib.makeLibraryPath [ pkgs.stdenv.cc.cc ]}"
            ];
            WorkingDir = "/workspace";
          };

          # Docker images are Linux-only
          meta.platforms = [ "x86_64-linux" "aarch64-linux" ];
        };

        # Architecture detection for Docker images
        dockerArch =
          if system == "x86_64-linux" then "amd64"
          else if system == "aarch64-linux" then "arm64"
          else "amd64";

        # Application image with detected architecture
        QNTXImage = mkQNTXImage dockerArch;

      in
      {
        packages = {
          # QNTX CLI binary
          qntx = qntx;

          # WASM module (ats compiled to wasm32-unknown-unknown)
          ats-wasm = ats-wasm;

          # Rust FFI static libraries — exposed so CI can build them directly
          # without going through the full qntx binary build. One build holds
          # all three; the three names stay for the workflows that use them.
          ats-ffi = ats-ffi;
          ats-sqlite-ffi = ats-ffi;
          ats-duckdb-ffi = ats-ffi;
          ats-postgres-ffi = ats-ffi;

          # The compiled dependencies, named so CI can push them to the cache:
          # build-time inputs of qntx, they are not in its closure, and a node
          # that could not fetch them compiled every crate again.
          ats-ffi-deps = ats-ffi-deps;
          ats-wasm-deps = ats-wasm-deps;

          # Static documentation site with provenance and infrastructure docs
          # For CI builds with full provenance, pass additional args
          docs-site = pkgs.callPackage ./sitegen {
            gitRevision = self.rev or self.dirtyRev or "unknown";
            gitShortRev = self.shortRev or self.dirtyShortRev or "unknown";
            gitCommitDate = if self ? lastModified then self.lastModified else null;

            # Nix infrastructure metadata for self-documenting builds
            nixPackages = [
              { name = "qntx"; description = "QNTX CLI - main command-line interface"; }
              { name = "qntx-code"; description = "Code analysis plugin with Git integration"; }
              { name = "ats-wasm"; description = "ats compiled to WASM for Go integration via wazero"; }
              { name = "docs-site"; description = "Static documentation website"; }
            ];

            nixApps = [
              { name = "build-docs-site"; description = "Build documentation and copy to web/site/"; }
              { name = "generate-proto"; description = "Generate gRPC code from proto files"; }
            ];

            nixContainers = [
              {
                name = "Image";
                description = "QNTX Application Image";
                image = "ghcr.io/teranos/qntx:latest";
                architectures = [ "amd64" "arm64" ];
                ports = [ ];
              }
              {
                name = "qntx-code Plugin";
                description = "Code analysis plugin container";
                image = "ghcr.io/teranos/qntx-code-plugin:latest";
                architectures = [ "amd64" "arm64" ];
                ports = [ "9000/tcp" ];
              }
            ];
          };

          # Default: CLI binary for easy installation
          default = qntx;

          # 「[Opus 5.5] The etcd ats-etcd is tested against, server/parity/etcd_<version>_<rev>.」
          etcd = pkgs.etcd;

          # 「[Opus 5.6] Google's own Firestore emulator, which ats-firestore is tested against,」
          # 「[Opus 5.6] with the Java it runs on. Google's script around the jar leaves the Java」
          # 「[Opus 5.6] running when it is stopped itself, so the jar is started here.」
          firestore-emulator = pkgs.writeShellScriptBin "firestore-emulator" ''
            exec ${pkgs.jre_headless}/bin/java -Duser.language=en \
              -cp ${pkgs.google-cloud-sdk.components.cloud-firestore-emulator}/google-cloud-sdk/platform/cloud-firestore-emulator/cloud-firestore-emulator.jar \
              com.google.cloud.datastore.emulator.firestore.CloudFirestore "$@"
          '';
        } // pkgs.lib.optionalAttrs pkgs.stdenv.isLinux {

          qntx-image = QNTXImage;
          qntx-image-amd64 = mkQNTXImage "amd64";
          qntx-image-arm64 = mkQNTXImage "arm64";
        } // pkgs.lib.optionalAttrs (builtins.elem system [ "x86_64-linux" "aarch64-linux" "aarch64-darwin" ]) {
          # Hermes is a separate agent runtime, not a Pyre PythonService provider.
          # getFlake uses an immutable upstream commit; Hermes' own flake.lock
          # supplies its uv2nix, npm and Nix dependency graph. No system Python.
          # Keep the revision identical to server/parity/hermes_*/manifest.json.
          hermes = (builtins.getFlake
            "github:NousResearch/hermes-agent/bf0203a794a07aac3ff764972ab9087baa4e4f4e"
          ).packages.${system}.minimal;
        } // pkgs.lib.optionalAttrs (builtins.elem system [ "x86_64-linux" "aarch64-linux" "aarch64-darwin" ]) {
          # The pinned Supabase Postgres server, which make parity runs
          # ats-postgres's migrations in: postgresql_17, the server psql_17 is
          # built on, without its extensions. ats-postgres uses none, and the
          # extensions are what does not fit on a runner's disk when built
          # from source. The systems are the ones its flake.nix builds for,
          # named here so that listing ours does not evaluate theirs.
          postgres = supabase-postgres.packages.${system}.postgresql_17;
        };

        # Development shell with same tools
        devShells.default = pkgs.mkShell {
          buildInputs = [
            go
            pkgs.rustc
            pkgs.cargo
            pkgs.rustfmt
            # Without this, `cargo clippy` in the dev shell falls through PATH
            # to a rustup clippy-driver, which stands in for rustc while
            # checking and then rejects every artifact this toolchain built
            # (E0514). The versions must come from the same place.
            pkgs.clippy
            # The sacred-error gate. Pinned by the nixpkgs rev above, so the
            # version is not whatever `go install` last left in ~/go/bin.
            goPkgs.golangci-lint
            pkgs.sqlite
            duckdbPinned
            pkgs.python313
            pkgs.pkg-config
            # 「[Opus 5.5] libACP's one dependency: `make libacp` builds it here.」
            pkgs.json_c
            pkgs.protobuf
            pkgs.onnxruntime
            pkgs.wasm-pack
            # nixpkgs' rustc links wasm32 with lld from PATH, which `make ats`
            # needs and ats-wasm above adds for the same reason.
            pkgs.lld
            pkgs.bun
          ] ++ pre-commit-check.enabledPackages;

          # Make Python available to PyO3 builds in dev shell
          PYO3_PYTHON = "${pkgs.python313}/bin/python3";

          # Make ONNX Runtime available to Rust builds (embeddings)
          shellHook = pre-commit-check.shellHook + ''
            export LD_LIBRARY_PATH="${pkgs.onnxruntime}/lib:''${LD_LIBRARY_PATH:-}"
            export DYLD_LIBRARY_PATH="${pkgs.onnxruntime}/lib:''${DYLD_LIBRARY_PATH:-}"
            export ORT_DYLIB_PATH="${pkgs.onnxruntime}/lib"
            export ORT_LIB_LOCATION="${pkgs.onnxruntime}/lib"
          '';
        };

        # Expose pre-commit checks
        checks = {
          pre-commit = pre-commit-check;
          qntx-build = qntx; # Ensure QNTX builds
          docs-site-builds = self.packages.${system}.docs-site; # Ensure docs site builds
          docs-site-links = pkgs.runCommand "docs-site-link-check"
            {
              nativeBuildInputs = [ pkgs.lychee ];
              docsSite = self.packages.${system}.docs-site;
              # lychee builds its HTTP client even --offline, and refuses to
              # without CA certificates, which the sandbox has none of.
              SSL_CERT_FILE = "${pkgs.cacert}/etc/ssl/certs/ca-bundle.crt";
            }
            ''
              # Check internal links only (offline mode)
              ${pkgs.lychee}/bin/lychee --offline --no-progress $docsSite/*.html $docsSite/**/*.html || {
                echo "Link validation failed. Some internal links are broken."
                exit 1
              }

              # Success marker
              touch $out
            '';
        } // pkgs.lib.optionalAttrs pkgs.stdenv.isLinux {
          # Docker image checks are Linux-only
          qntx-image = QNTXImage; # Ensure QNTX image builds
        };

        # A deployment's build: QNTX.lib.${system}.withTablet ./tablet-of-reach
        lib = { inherit withTablet; };

        # Formatter for 'nix fmt'
        formatter = pkgs.nixpkgs-fmt;

        # Apps for common tasks
        apps =
          let
            protoApps = import ./proto.nix { inherit pkgs; };
          in
          {
            build-docs-site = {
              type = "app";
              program = toString (pkgs.writeShellScript "build-docs-site" ''
                set -e
                echo "Building documentation site..."
                ${pkgs.nix}/bin/nix build .#docs-site

                echo "Copying to web/site/..."
                mkdir -p web/site
                chmod -R +w web/site 2>/dev/null || true
                rm -rf web/site/*
                cp -r result/* web/site/
                chmod -R +w web/site

                echo "Documentation site built and copied to web/site/"
                echo "Files:"
                ls -lh web/site/
              '');
            };

            generate-proto = protoApps.generate-proto;
            generate-proto-go = protoApps.generate-proto-go;
            generate-proto-typescript = protoApps.generate-proto-typescript;
          };
      }
    ));
}
