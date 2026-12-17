# 「[Fable 5.2] The Built for a Mac workflow. .github/workflows/built-mac.yml is emitted from this」
# 「[Fable 5.2] and is never edited by hand:」
#
#   「[Fable 5.2] nix eval --json --file ci/built-mac.nix | jq . > .github/workflows/built-mac.yml」
#
# "it doesnt need to run every pr"
# "it doesnt need to block us"
# "the mac build isnt critical"
# "the linux ones are"
# "mac on main is fine"
# "and mac should not run faster than once per hour as well, no need to"
#
# "Memory contention on this machine remains to be a big blocking issue"
# 「[Opus 5.5] For an arm64 Mac, QNTX-aarch64-macos-<commit>.tar.gz: a Mac that built QNTX」
# 「[Opus 5.5] itself spent hours of its own memory on it, 2026-12-12, with its swap at 14945 of」
# 「[Opus 5.5] 15360 MB.」
# 「[Fable 5.2] Once an hour the commit head names on built-main (ci/built.nix) is asked, and its」
# 「[Fable 5.2] Mac tree is built and put beside its Linux one, where it is not there yet.」
# 「[Fable 5.2] On 2026-12-17 GitHub had no Mac free for a quarter of an hour, twice,」
# 「[Fable 5.2] and a Linux node waited for a tree it never asks for.」
let
  latest = (import ./branch-latest.nix).jobs.build.steps;
  # 「[Fable 5.2] A step of Branch Latest by its name; one renamed or gone there fails this eval.」
  step =
    name:
    let
      found = builtins.filter (s: s.name == name) latest;
    in
    if builtins.length found == 1 then
      builtins.head found
    else
      throw "ci/built-mac.nix: ci/branch-latest.nix has no single step named ${name}";

  commit = "\${{ needs.asked.outputs.commit }}";
  release = "built-main";
in
{
  name = "Built for a Mac";

  on.schedule = [ { cron = "17 * * * *"; } ];

  concurrency = {
    group = "built-mac";
    cancel-in-progress = false;
  };

  permissions = {
    contents = "write";
    actions = "read";
  };

  jobs.asked = {
    name = "the commit a Mac has no tree of";
    runs-on = "ubuntu-latest";
    outputs.commit = "\${{ steps.head.outputs.commit }}";
    env = {
      RELEASE = release;
      GH_TOKEN = "\${{ github.token }}";
      GH_REPO = "\${{ github.repository }}";
    };
    steps = [
      {
        name = "head";
        id = "head";
        run = ''
          COMMIT=$(gh release download "$RELEASE" --pattern head --output -)
          HELD=$(gh release view "$RELEASE" --json assets --jq '.assets[].name')
          # "mac should not run faster than once per hour"
          # 「[Fable 5.2] A Mac GitHub gave late began its build late: the hour is counted from then.」
          AGO=$(date -u -d '1 hour ago' +%Y-%m-%dT%H:%M:%SZ)
          for run in $(gh api "repos/$GH_REPO/actions/workflows/built-mac.yml/runs?per_page=4" --jq '.workflow_runs[].id'); do
            BEGAN=$(gh api "repos/$GH_REPO/actions/runs/$run/jobs" --jq '.jobs[] | select(.name == "QNTX, as a tree a Mac is put" and .runner_id > 0) | .started_at')
            if [[ "$BEGAN" > "$AGO" ]]; then
              echo "a Mac began building at $BEGAN, within the hour"
              exit 0
            fi
          done
          case "$HELD" in
            *"QNTX-aarch64-macos-$COMMIT.tar.gz"*) echo "a Mac has its tree of $COMMIT" ;;
            *) echo "commit=$COMMIT" >> "$GITHUB_OUTPUT" ;;
          esac
        '';
      }
    ];
  };

  # "Memory contention on this machine remains to be a big blocking issue"
  # "the general tendency or move, is to go from homebrew to homemanager"
  # 「[Opus 5.5] QNTX for an arm64 Mac as the Mac built it for itself: the Rust libraries static,」
  # 「[Opus 5.5] ats.wasm for wazero, and qntx and qntx-claude-plugin built with rustsqlite,」
  # 「[Opus 5.5] qntxwasm and rustetcd, by the Go go.mod names and the Mac's own linker. It asks」
  # 「[Opus 5.5] only what every Mac holds (/usr/lib, /System).」
  jobs.tree-macos = {
    name = "QNTX, as a tree a Mac is put";
    needs = [ "asked" ];
    "if" = "needs.asked.outputs.commit != ''";
    runs-on = "macos-latest";
    env = {
      COMMIT = commit;
      RELEASE = release;
      GH_TOKEN = "\${{ github.token }}";
    };
    steps = [
      {
        name = "Checkout repository";
        uses = "actions/checkout@v5";
        "with" = {
          ref = commit;
          # 「[Fable 5.2] The tags, so git describe names the build by the one it is past.」
          fetch-depth = 0;
        };
      }
      (step "Compute version tag")
      {
        uses = "actions/setup-go@v5";
        "with".go-version-file = "go.mod";
      }
      {
        name = "Install Nix";
        # 「[Opus 5.5] v30, as darwin-cache runs nix on macos-latest: v26 failed to install there.」
        uses = "cachix/install-nix-action@v30";
        "with".extra_nix_config = ''
          experimental-features = nix-command flakes
        '';
      }
      (step "Setup Cachix")
      {
        # 「[Opus 5.5] The Rust libraries and ats.wasm as QNTX's flake builds them for aarch64-darwin,」
        # 「[Opus 5.5] from cachix where Branch Latest's darwin-cache put them; nothing of Homebrew.」
        name = "The Rust libraries, static, and ats.wasm";
        run = ''
          FFI=$(nix build .#ats-ffi --print-out-paths --no-link --print-build-logs)
          WASM=$(nix build .#ats-wasm --print-out-paths --no-link --print-build-logs)
          mkdir -p target/release
          cp "$FFI/lib/libats_sqlite.a" "$FFI/lib/libats_etcd.a" target/release/
          cp "$WASM/lib/ats.wasm" ats/wasm/ats.wasm
        '';
      }
      {
        name = "The tree";
        run = ''
          VERSION=github.com/teranos/QNTX/internal/version
          FLAGS="-X '$VERSION.VersionTag=''${{ steps.version.outputs.tag }}' -X '$VERSION.BuildTime=built' -X '$VERSION.CommitHash=$COMMIT'"
          mkdir tree
          go build -tags rustsqlite,qntxwasm,rustetcd -ldflags="$FLAGS" -o tree/qntx ./cmd/qntx
          go build -tags rustsqlite,qntxwasm,rustetcd -ldflags="$FLAGS" -o tree/qntx-claude-plugin ./plugins/claude
          for b in tree/qntx tree/qntx-claude-plugin; do
            otool -L "$b"
            if otool -L "$b" | tail -n +2 | grep -v -q -e '^[[:space:]]*/usr/lib/' -e '^[[:space:]]*/System/Library/'; then
              echo "$b asks what a Mac does not hold"
              exit 1
            fi
          done
          printf '%s\n' "$COMMIT" > tree/commit
          tar -czf "QNTX-aarch64-macos-$COMMIT.tar.gz" -C tree .
          ls -l "QNTX-aarch64-macos-$COMMIT.tar.gz"
        '';
      }
      {
        name = "It starts from the tree, opened where nothing was built";
        run = ''
          mkdir -p "$RUNNER_TEMP/opened"
          tar -xzf "QNTX-aarch64-macos-$COMMIT.tar.gz" -C "$RUNNER_TEMP/opened"
          test "$(cat "$RUNNER_TEMP/opened/commit")" = "$COMMIT"
          cd "$RUNNER_TEMP"
          env -i HOME="$RUNNER_TEMP" PATH=/usr/bin:/bin "$RUNNER_TEMP/opened/qntx" version
        '';
      }
      {
        name = "On the release a machine asks";
        run = ''
          gh release upload "$RELEASE" "QNTX-aarch64-macos-$COMMIT.tar.gz" --clobber
        '';
      }
    ];
  };
}
