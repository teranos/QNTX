# The Built workflow. .github/workflows/built.yml is emitted from this and is
# never edited by hand:
#
#   nix eval --json --file ci/built.nix | jq . > .github/workflows/built.yml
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
  release = "\${{ github.event_name == 'pull_request' && format('built-pull-{0}', github.event.pull_request.number) || 'built-main' }}";
in
{
  name = "Built";

  on = {
    push = {
      branches = [ "main" ];
      paths-ignore = [ "docs/**" "**/*.md" ];
    };
    pull_request.types = [ "opened" "synchronize" "reopened" "closed" ];
  };

  concurrency = {
    group = "built-\${{ github.event.pull_request.number || github.ref_name }}";
    cancel-in-progress = false;
  };

  permissions.contents = "write";

  jobs.tree = {
    name = "QNTX, as a tree a machine is put";
    "if" = "!(${closed}) && ${ours}";
    runs-on = "\${{ matrix.runner }}";
    # 「[Fable 5.2] One build: the matrix is here because Branch Latest's packaging names its arch by it.」
    strategy.matrix.include = [
      {
        arch = "amd64";
        runner = "ubuntu-latest";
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
          tar -xzf release/qntx-built-linux-amd64.tar.gz -C tree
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
          tar -czf "QNTX-x86_64-linux-$COMMIT.tar.gz" -C tree .
          ls -l "QNTX-x86_64-linux-$COMMIT.tar.gz"
        '';
      }
      {
        name = "It starts from the tree, opened where nothing was built";
        run = ''
          mkdir opened
          tar -xzf "QNTX-x86_64-linux-$COMMIT.tar.gz" -C opened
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
              --notes "QNTX for x86_64 Linux as a tree for each commit, and head naming the newest: what mycelia puts on a machine that serves QNTX."
          fi
          gh release upload "$RELEASE" "QNTX-x86_64-linux-$COMMIT.tar.gz" --clobber
          printf '%s\n' "$COMMIT" > head
          gh release upload "$RELEASE" head --clobber
          gh release view "$RELEASE" --json assets --jq '.assets | map(select(.name != "head")) | sort_by(.createdAt) | reverse | .[3:] | .[].name' |
            while read -r old; do gh release delete-asset "$RELEASE" "$old" --yes; done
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
