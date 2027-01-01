# 「[Fable 5.2] The Built workflow. .github/workflows/built.yml is emitted from this and is」
# 「[] never edited by hand:」
#
#   「[Fable 5.2] nix eval --json --file ci/built.nix | jq . > .github/workflows/built.yml」
#
# "No more custom scripts"
# "Mycelia own's all of it, entirely, is it's stronger form, and resource aware."
# "Mycelia owned in the way that Mycelia will update itself, and the rest without needing the rest"
# "and then, when Mycelia truly owns it, the stacks can die"
#
# 「[Fable 5.2] A machine that serves QNTX has it put by mycelia (Ground-Institute/mycelia stands.d),」
# 「[Fable 5.2] which asks a project for one thing: a release built-main holding a tree for each」
# 「[Fable 5.2] commit of main, QNTX-x86_64-linux-<commit>.tar.gz, and a file `head` naming the」
# 「[Fable 5.2] newest. A pull request has built-pull-<number>, laid out the same, while it is」
# 「[Fable 5.2] open; it goes when the pull request closes.」
#
# "the mac build isnt critical"
# "the linux ones are"
# 「[Fable 5.2] An arm64 Mac's tree is built by ci/built-mac.nix, and nothing here waits for it.」
#
# 「[Fable 5.2] The tree is the tarball Branch Latest ships (docs/release.md), built and packaged by」
# 「[Fable 5.2] its own steps, taken from ci/branch-latest.nix by their names, with `commit` beside」
# 「[Fable 5.2] the binary: the commit it was built from.」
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
      throw "ci/built.nix: ci/branch-latest.nix has no single step named ${name}";

  closed = "github.event.action == 'closed'";
  ours = "(github.event_name == 'push' || github.event.pull_request.head.repo.full_name == github.repository)";
  commit = "\${{ github.event.pull_request.head.sha || github.sha }}";
  # "and for Mycelia to be able to target a secondary branch for following besides main"
  # 「[Opus 5.5] A pushed branch is built onto its own release, built-<branch>: built-main for main.」
  release = "\${{ github.event_name == 'pull_request' && format('built-pull-{0}', github.event.pull_request.number) || format('built-{0}', github.ref_name) }}";

  treeOf = { name, arch, runner, machine }: {
    inherit name;
    "if" = "!(${closed}) && ${ours}";
    runs-on = "\${{ matrix.runner }}";
    # 「[Fable 5.2] One build: the matrix is here because Branch Latest's packaging names its arch by it.」
    strategy.matrix.include = [
      {
        inherit arch runner;
      }
    ];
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
          # The tags, so git describe names the build by the one it is past.
          fetch-depth = 0;
        };
      }
      (step "Compute version tag")
      {
        # 「[Fable 5.2] What Branch Latest's packaging names its tarball by.」
        name = "Name the packaging's tarball";
        id = "branch";
        run = ''echo "name=built" >> "$GITHUB_OUTPUT"'';
      }
      (step "Install Nix")
      (step "Setup Cachix")
      (step "Build QNTX binary")
      (step "Package binary with bundled libduckdb")
      {
        name = "The tree";
        run = ''
          mkdir tree
          tar -xzf release/qntx-built-linux-${arch}.tar.gz -C tree
          # 「[Fable 5.2] qntx asks libjson-c.so.5, which Branch Latest's tarball leaves to the machine」
          # 「[Fable 5.2] (a Debian with nothing added has none: "libjson-c.so.5: cannot open shared」
          # 「[Fable 5.2] object file"). The tree carries it beside libduckdb, held to the same glibc.」
          JSONC=$(ldd result/bin/qntx | awk '/libjson-c/ {print $3}')
          if [ -z "$JSONC" ]; then
            echo "libjson-c not found in qntx dependencies"
            ldd result/bin/qntx
            exit 1
          fi
          cp -L "$JSONC" tree/lib/libjson-c.so.5
          chmod u+w tree/lib/libjson-c.so.5
          NEEDS=$(objdump -T tree/lib/libjson-c.so.5 | grep -oE 'GLIBC_2\.[0-9]+' | sort -t. -k2 -n -u | tail -1)
          if [ "''${NEEDS#GLIBC_2.}" -gt 41 ]; then
            echo "libjson-c needs $NEEDS, past the node's GLIBC_2.41"
            exit 1
          fi
          echo "libjson-c, needing $NEEDS"
          printf '%s\n' "$COMMIT" > tree/commit
          tar -czf "QNTX-${machine}-linux-$COMMIT.tar.gz" -C tree .
          ls -l "QNTX-${machine}-linux-$COMMIT.tar.gz"
        '';
      }
      {
        name = "It starts from the tree, opened where nothing was built";
        run = ''
          mkdir opened
          tar -xzf "QNTX-${machine}-linux-$COMMIT.tar.gz" -C opened
          test "$(cat opened/commit)" = "$COMMIT"
          docker run --rm -v "$PWD/opened":/qntx:ro debian:trixie-slim sh -c '
            test ! -e /nix
            if ldd /qntx/qntx /qntx/qntx-claude-plugin /qntx/lib/*.so* | grep "not found"; then
              echo "the tree asks the machine for the libraries above"
              exit 1
            fi
            /qntx/qntx version
          '
        '';
      }
      {
        name = "On the release a machine asks";
        run = ''
          if ! gh release view "$RELEASE" > /dev/null 2>&1; then
            gh release create "$RELEASE" --prerelease --target "$COMMIT" --title "$RELEASE" \
              --notes "QNTX for x86_64 and arm64 Linux and for an arm64 Mac as a tree for each commit, and head naming the newest: what mycelia puts on a machine that serves QNTX." || gh release view "$RELEASE" > /dev/null
          fi
          gh release upload "$RELEASE" "QNTX-${machine}-linux-$COMMIT.tar.gz" --clobber
        '';
      }
    ];
  };
in
{
  name = "Built";

  on = {
    push = {
      branches = [
        "main"
        "*-stack"
      ];
      paths-ignore = [ "docs/**" "**/*.md" ];
    };
    pull_request.types = [ "opened" "synchronize" "reopened" "closed" ];
  };

  concurrency = {
    group = "built-\${{ github.event.pull_request.number || github.ref_name }}";
    cancel-in-progress = false;
  };

  permissions.contents = "write";

  jobs.tree = treeOf {
    name = "QNTX, as a tree a machine is put";
    arch = "amd64";
    runner = "ubuntu-latest";
    machine = "x86_64";
  };

  # 「[Opus 5.6] An arm64 Linux machine's tree, built and opened on one, as Branch Latest builds arm64. Like the Mac's」
  # 「[Opus 5.6] it holds up no head.」
  jobs.tree-arm = treeOf {
    name = "QNTX, as a tree an arm64 machine is put";
    arch = "arm64";
    runner = "ubuntu-24.04-arm";
    machine = "aarch64";
  };

  # "it doesnt need to block us"
  # 「[Fable 5.2] head names the commit once its Linux tree is on the release. A Mac that asks before」
  # 「[Fable 5.2] its own is there keeps what stands, and asks again. The twelve newest trees are kept.」
  jobs.head = {
    name = "head names the commit the tree is of";
    "if" = "!(${closed}) && ${ours}";
    needs = [ "tree" ];
    runs-on = "ubuntu-latest";
    env = {
      COMMIT = commit;
      RELEASE = release;
      GH_TOKEN = "\${{ github.token }}";
      GH_REPO = "\${{ github.repository }}";
    };
    steps = [
      {
        name = "head";
        run = ''
          printf '%s\n' "$COMMIT" > head
          gh release upload "$RELEASE" head --clobber
          gh release view "$RELEASE" --json assets --jq '.assets | map(select(.name != "head")) | sort_by(.createdAt) | reverse | .[12:] | .[].name' |
            while read -r old; do gh release delete-asset "$RELEASE" "$old" --yes; done
        '';
      }
    ];
  };

  # "Goal set: QNTX on G"
  # 「[Opus 5.6] G has no IPv4 and GitHub answers over IPv4 alone, so main's Linux trees are in G's bucket at Google」
  # 「[Opus 5.6] as well, laid out there as GitHub has them, where mycelia on G asks (sbvh-nl/g.sbvh.nl infra/builds.tf).」
  # 「[Opus 5.6] qg-stack is what G is given before it is main's. No key of Google's is kept here: the job shows the」
  # 「[Opus 5.6] token GitHub signs for it. head goes last, never from a cache; the three newest trees stay.」
  jobs.google = {
    name = "The tree at Google, for G";
    "if" = "github.event_name == 'push' && (github.ref_name == 'main' || github.ref_name == 'qg-stack')";
    needs = [ "head" ];
    runs-on = "ubuntu-latest";
    timeout-minutes = 10;
    permissions = {
      contents = "read";
      id-token = "write";
    };
    env = {
      COMMIT = commit;
      RELEASE = release;
      GH_TOKEN = "\${{ github.token }}";
      GH_REPO = "\${{ github.repository }}";
      AT = "gs://g-sbvh-nl-builds/\${{ github.repository }}/releases/download/built-\${{ github.ref_name }}";
    };
    steps = [
      {
        uses = "google-github-actions/auth@v3";
        "with" = {
          project_id = "g-sbvh-nl";
          workload_identity_provider = "projects/927857221726/locations/global/workloadIdentityPools/github/providers/actions";
        };
      }
      { uses = "google-github-actions/setup-gcloud@v3"; }
      {
        name = "The tree, then head, then the old ones go";
        run = ''
          tree="QNTX-x86_64-linux-$COMMIT.tar.gz"
          gh release download "$RELEASE" --pattern "$tree"
          gcloud storage cp --no-user-output-enabled "$tree" "$AT/$tree"
          printf '%s\n' "$COMMIT" > head
          gcloud storage cp --no-user-output-enabled --cache-control=no-store head "$AT/head"
          gcloud storage ls -l "$AT/QNTX-*" | grep gs:// | sort -k2 -r | tail -n +4 | awk '{print $3}' |
            while read -r old; do gcloud storage rm --no-user-output-enabled "$old"; echo "gone $old"; done
          gcloud storage ls -l "$AT/"
        '';
      }
    ];
  };

  jobs.over = {
    name = "a closed pull request's trees go";
    "if" = "github.event_name == 'pull_request' && ${closed} && github.event.pull_request.head.repo.full_name == github.repository";
    runs-on = "ubuntu-latest";
    env = {
      RELEASE = release;
      GH_TOKEN = "\${{ github.token }}";
      GH_REPO = "\${{ github.repository }}";
    };
    steps = [
      {
        name = "The release of the pull request is deleted";
        run = "gh release delete \"$RELEASE\" --cleanup-tag --yes 2>/dev/null || echo \"$RELEASE was not there\"";
      }
    ];
  };
}
