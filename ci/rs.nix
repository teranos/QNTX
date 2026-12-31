# The Rust workflow. .github/workflows/rs.yml is emitted from this and is never
# edited by hand:
#
#   nix eval --json --file ci/rs.nix | jq . > .github/workflows/rs.yml
#
# JSON is YAML, so GitHub reads the emitted file as it is.
let
  checkout = {
    name = "Checkout repository";
    uses = "actions/checkout@v5";
  };

  installNix = {
    name = "Install Nix";
    uses = "cachix/install-nix-action@v26";
    "with".extra_nix_config = ''
      experimental-features = nix-command flakes
    '';
  };

  cachix = {
    name = "Setup Cachix";
    uses = "cachix/cachix-action@v14";
    "with" = {
      name = "qntx";
      authToken = "\${{ secrets.CACHIX_AUTH_TOKEN }}";
    };
  };

  rustCache = {
    name = "Cache Rust dependencies";
    uses = "swatinem/rust-cache@v2";
  };
in
{
  name = "Rust";

  # A newer push to the same ref makes this run's answer stale.
  concurrency = {
    group = "\${{ github.workflow }}-\${{ github.ref }}";
    cancel-in-progress = true;
  };

  on = {
    pull_request = {
      branches = [ "main" ];
      paths = [
        "**/*.rs"
        "crates/qntx/Cargo.toml"
        "crates/ats/Cargo.toml"
        "crates/ats-sqlite/Cargo.toml"
        "crates/ats-duckdb/Cargo.toml"
        "crates/ats-postgres/Cargo.toml"
        "crates/ats-azuresql/Cargo.toml"
        "crates/ats-etcd/Cargo.toml"
        "crates/ats-firestore/Cargo.toml"
        "crates/ats-wasm/Cargo.toml"
        "ats/storage/duckdbcgo/**"
        "cmd/qntx/commands/database_parquet.go"
        "cmd/qntx/commands/landing_queries_test.go"
        "internal/db/duckdb/migrations/**"
        "ats/storage/postgrescgo/**"
        "cmd/qntx/commands/namespace_postgres.go"
        "cmd/qntx/commands/namespace_postgres_test.go"
        "cmd/qntx/commands/namespace_record_test.go"
        "internal/db/postgres/migrations/**"
        "cmd/parity/**"
        "scripts/with-postgres.sh"
        "ats/storage/azuresqlcgo/**"
        "cmd/qntx/commands/namespace_azuresql*.go"
        "cmd/qntx/commands/pausing_record.go"
        "internal/db/azuresql/migrations/**"
        "scripts/with-sqlserver.sh"
        "ats/storage/firestorecgo/**"
        "cmd/qntx/commands/namespace_firestore.go"
        "cmd/qntx/commands/namespace_firestore_test.go"
        "scripts/with-firestore.sh"
        "scripts/with-etcd.sh"
        "scripts/with-etcd.test.sh"
        "ats/storage/etcdcgo/**"
        "server/machine_says*.go"
        "flake.lock"
        ".github/workflows/rs.yml"
      ];
    };
    push = {
      branches = [
        "main"
        "claude/**"
      ];
      paths = [
        "**/*.rs"
        "crates/qntx/Cargo.toml"
        "crates/ats-wasm/Cargo.toml"
      ];
    };
    workflow_dispatch = null;
  };

  jobs = {
    ats-sqlite = {
      name = "SQLite Backend";
      runs-on = "ubuntu-latest";
      container = {
        image = "ghcr.io/teranos/qntx-ci:latest";
        credentials = {
          username = "\${{ github.actor }}";
          password = "\${{ secrets.GITHUB_TOKEN }}";
        };
      };

      steps = [
        checkout

        {
          name = "Configure git safe directory";
          run = "git config --global --add safe.directory /__w/QNTX/QNTX";
        }

        rustCache

        # The workspace, not a list. Crates whose tests
        # never ran in CI (laye-*, ats-id, qntx-proto, qntx-ffi-common) run
        # here now. ats-duckdb tests need libduckdb and run via the Makefile's
        # parquet path; ats-postgres tests need a Postgres and run in the job
        # that has the pinned one; qntx-reduce is PyO3 and builds only via Nix.
        # 「[Opus 5.5] ats-etcd tests need an etcd and run in the job that has the pinned one.」
        # 「[Opus 5.6] ats-firestore tests need Google's emulator and run in the job that has it.」
        {
          name = "Test Rust libraries";
          run = "cargo test --workspace --exclude ats-duckdb --exclude ats-postgres --exclude ats-azuresql --exclude ats-etcd --exclude ats-firestore --exclude qntx-reduce-plugin";
        }

        {
          name = "Build release with FFI";
          run = ''
            cargo build --release --package ats-sqlite --features ffi --lib
            ls -la target/release/libats_sqlite.* || echo "No library files found"
          '';
        }

        {
          name = "Test CGO integration";
          run = ''
            export LD_LIBRARY_PATH=$PWD/target/release:$LD_LIBRARY_PATH
            export DYLD_LIBRARY_PATH=$PWD/target/release:$DYLD_LIBRARY_PATH
            go test -tags rustsqlite -v ./ats/storage/sqlitecgo/...
          '';
        }
      ];
    };

    # DuckDB backend (ADR-024). Uses Nix so libduckdb from nixpkgs is available.
    # cargo-test is skipped here — qntx-proto's protoc build script doesn't
    # survive the mixed-cache environment we'd otherwise create.
    ats-duckdb = {
      name = "DuckDB Backend";
      runs-on = "ubuntu-latest";

      steps = [
        checkout

        installNix

        cachix

        # Both, because a parquet node links both: attestations and watchers go
        # to the parquet store, and the operational tables beside them are still
        # SQLite (cmd/qntx/commands/database_parquet.go).
        {
          name = "Build FFI static libs via Nix";
          run = ''
            nix build .#ats-duckdb-ffi --print-build-logs --out-link result-duckdb
            nix build .#ats-sqlite-ffi --print-build-logs --out-link result-sqlite
            ls -la result-duckdb/lib/ result-sqlite/lib/
          '';
        }

        {
          name = "Stage FFI libs for CGO";
          run = ''
            mkdir -p target/release
            cp result-duckdb/lib/libats_duckdb.* target/release/
            cp result-sqlite/lib/libats_sqlite.* target/release/
          '';
        }

        # 「[Opus 5.6] The tests beside the crate's code, as the Makefile's test-parquet runs」
        # 「[Opus 5.6] them, and what holds DuckDB to AttestationStore's contract」
        # 「[Opus 5.6] (ats::storage::conformance). Without a step of their own nothing in CI」
        # 「[Opus 5.6] would run either.」
        {
          name = "Test ats-duckdb, and against AttestationStore's contract";
          run = "nix develop --command cargo test --package ats-duckdb --lib --test conformance";
        }

        {
          name = "Run Go CGO smoke test + performance floor";
          run = ''
            nix develop --command bash -c 'export LD_LIBRARY_PATH="$PWD/target/release:''${LD_LIBRARY_PATH:-}" && go test -tags rustduckdb -v -timeout 5m ./ats/storage/duckdbcgo/... ./cmd/qntx/commands/ ./cmd/parity/'
          '';
        }
      ];
    };

    # Postgres backend. The pinned Supabase Postgres server is built from
    # Supabase's flake, with their cache as a substituter; every test here runs
    # against a server of its own that scripts/with-postgres.sh starts from it,
    # make parity's included.
    ats-postgres = {
      name = "Postgres Backend";
      runs-on = "ubuntu-latest";

      steps = [
        checkout

        (installNix // {
          "with".extra_nix_config = installNix."with".extra_nix_config + ''
            extra-substituters = https://nix-postgres-artifacts.s3.amazonaws.com
            extra-trusted-public-keys = nix-postgres-artifacts:dGZlQOvKcNEjvT7QEAJbcV6b6uk7VF/hWMjhYleiaLI=
          '';
        })

        cachix

        # The three a node links, and the server make parity runs in.
        {
          name = "Build FFI static libs and the pinned Postgres via Nix";
          run = ''
            nix build .#ats-postgres-ffi --print-build-logs --out-link result-postgres-ffi
            nix build .#ats-duckdb-ffi --print-build-logs --out-link result-duckdb
            nix build .#ats-sqlite-ffi --print-build-logs --out-link result-sqlite
            nix build .#postgres --print-build-logs --out-link result-postgres
            ls -la result-postgres-ffi/lib/ result-duckdb/lib/ result-sqlite/lib/ result-postgres/bin/
          '';
        }

        {
          name = "Stage FFI libs for CGO";
          run = ''
            mkdir -p target/release
            cp result-postgres-ffi/lib/libats_postgres.* target/release/
            cp result-duckdb/lib/libats_duckdb.* target/release/
            cp result-sqlite/lib/libats_sqlite.* target/release/
          '';
        }

        {
          name = "Test ats-postgres";
          run = "scripts/with-postgres.sh result-postgres/bin nix develop --command cargo test --package ats-postgres";
        }

        {
          name = "Test the Go side and make parity";
          run = ''
            scripts/with-postgres.sh result-postgres/bin nix develop --command bash -c 'export LD_LIBRARY_PATH="$PWD/target/release:''${LD_LIBRARY_PATH:-}" && go test -tags rustduckdb,rustpostgres -v -timeout 5m ./ats/storage/postgrescgo/... ./cmd/qntx/commands/ ./cmd/parity/'
          '';
        }
      ];
    };

    # 「[Opus 5.6] Azure SQL backend, against a SQL Server in a container of its own that」
    # 「[Opus 5.6] scripts/with-sqlserver.sh starts.」
    ats-azuresql = {
      name = "Azure SQL Backend";
      runs-on = "ubuntu-latest";

      steps = [
        checkout

        installNix

        cachix

        {
          name = "Build FFI static libs via Nix and stage them for CGO";
          run = ''
            nix build .#ats-ffi --print-build-logs --out-link result-ffi
            mkdir -p target/release
            cp result-ffi/lib/libats_* target/release/
          '';
        }

        {
          name = "Test ats-azuresql";
          run = "scripts/with-sqlserver.sh nix develop --command cargo test --package ats-azuresql";
        }

        {
          name = "Test the Go side";
          run = ''
            scripts/with-sqlserver.sh nix develop --command bash -c 'export LD_LIBRARY_PATH="$PWD/target/release:''${LD_LIBRARY_PATH:-}" && go test -tags rustduckdb,rustazuresql -v -timeout 10m ./ats/storage/azuresqlcgo/... && go test -tags rustduckdb,rustazuresql -v -timeout 10m -run "AzureSQL" ./cmd/qntx/commands/'
          '';
        }
      ];
    };

    # 「[Opus 5.5] etcd backend. Every test here runs against a member of its own
    # 「[Opus 5.5] that scripts/with-etcd.sh starts from the pinned etcd,」
    # 「[Opus 5.5] server/parity/etcd_<version>_<rev>.」」
    ats-etcd = {
      name = "etcd Backend";
      runs-on = "ubuntu-latest";

      steps = [
        checkout

        installNix

        cachix

        {
          name = "Build the pinned etcd via Nix";
          run = ''
            nix build .#etcd --print-build-logs --out-link result-etcd
            result-etcd/bin/etcd --version
          '';
        }

        {
          name = "Test scripts/with-etcd.sh";
          run = "scripts/with-etcd.test.sh";
        }

        {
          name = "Test ats-etcd";
          run = "scripts/with-etcd.sh result-etcd/bin nix develop --command cargo test --package ats-etcd --features ffi --no-fail-fast -- --show-output";
        }

        {
          name = "Test the Go side";
          run = ''
            scripts/with-etcd.sh result-etcd/bin nix develop --command bash -c 'make rust-sqlite rust-etcd && export LD_LIBRARY_PATH="$PWD/target/release:''${LD_LIBRARY_PATH:-}" && go test -tags rustetcd -v -timeout 5m ./ats/storage/etcdcgo/...'
          '';
        }
      ];
    };

    # 「[Opus 5.6] Firestore backend. Every test here runs against an emulator of its own,」
    # 「[Opus 5.6] Google's, that scripts/with-firestore.sh starts.」
    ats-firestore = {
      name = "Firestore Backend";
      runs-on = "ubuntu-latest";

      steps = [
        checkout

        installNix

        cachix

        {
          name = "Build FFI static libs and Google's emulator via Nix";
          run = ''
            nix build .#ats-ffi --print-build-logs --out-link result-ffi
            nix build .#firestore-emulator --print-build-logs --out-link result-firestore
            mkdir -p target/release
            cp result-ffi/lib/libats_firestore.* result-ffi/lib/libats_duckdb.* result-ffi/lib/libats_sqlite.* target/release/
          '';
        }

        {
          name = "Test ats-firestore";
          run = "scripts/with-firestore.sh result-firestore/bin nix develop --command cargo test --package ats-firestore --features ffi --no-fail-fast";
        }

        {
          name = "Test the Go side";
          run = ''
            scripts/with-firestore.sh result-firestore/bin nix develop --command bash -c 'export LD_LIBRARY_PATH="$PWD/target/release:''${LD_LIBRARY_PATH:-}" && go test -tags rustduckdb,rustfirestore -v -timeout 5m ./ats/storage/firestorecgo/... ./cmd/qntx/commands/'
          '';
        }
      ];
    };

    # TODO: Replace dtolnay/rust-toolchain with Nix derivation (nix build .#ats-wasm)
    ats-wasm = {
      name = "WASM Bridge";
      runs-on = "ubuntu-latest";

      steps = [
        checkout

        {
          name = "Install Rust toolchain";
          uses = "dtolnay/rust-toolchain@stable";
          "with".targets = "wasm32-unknown-unknown";
        }

        rustCache

        {
          name = "Install wasm-pack";
          run = "cargo install wasm-pack --locked";
        }

        {
          name = "Set up Go";
          uses = "actions/setup-go@v5";
          "with".go-version-file = "go.mod";
        }

        {
          name = "Build WASM module";
          run = "make ats";
        }

        {
          name = "Test Go integration";
          run = "go test -v ./ats/wasm/...";
        }
      ];
    };
  };
}
