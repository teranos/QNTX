package claudecode

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// standInHerdr stands in for herdr-core: hc run starts what follows -- in
// --cwd, apart from the caller, and comes back at once, as --bg does. Each run
// is written down.
func standInHerdr(t *testing.T) (hc, ran string) {
	t.Helper()
	dir := t.TempDir()
	ran = filepath.Join(dir, "runs")
	script := "#!/bin/sh\n" +
		"printf '%s\\n' \"$*\" >> '" + ran + "'\n" +
		"cwd=.\n" +
		"while [ $# -gt 0 ]; do case \"$1\" in --cwd) cwd=$2; shift 2;; --) shift; break;; *) shift;; esac; done\n" +
		"cd \"$cwd\" && nohup \"$@\" >/dev/null 2>&1 &\n"
	hc = filepath.Join(dir, "hc")
	if err := os.WriteFile(hc, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return hc, ran
}

func TestATurnApartRunsInHerdrCore(t *testing.T) {
	// No core of the machine running the test is asked.
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	binary, ran := standIn(t, answered, 0, "")
	hc, runs := standInHerdr(t)
	home := t.TempDir()
	said := Said{
		Started: noted, Binary: binary, Home: home, Session: "s-1", Says: "what's 'uname -s'?",
		Model: "claude-opus-5-5", Effort: "low", Mode: "dontAsk", Token: "the-plan-token",
		Env: []string{"QNTX_SAID=it's $HOME"}, Apart: true, Herdr: hc,
	}

	answer, err := said.Run(context.Background(), func(Message) {})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	// The stand-in serves no session: the turn is said as one run of its own in
	// herdr-core, and the answer says why it was not said in a session there.
	if answer.NotInHerdr == nil || !strings.Contains(answer.NotInHerdr.Error(), "not said in a session") {
		t.Fatalf("why the turn was not said in a session is %v", answer.NotInHerdr)
	}
	if answer.Text != "It printed Darwin." {
		t.Errorf("the answer is %+v", answer)
	}
	if hcRuns := linesOf(t, runs); len(hcRuns) != 1 || !strings.HasPrefix(hcRuns[0], "run --bg --rm --no-parent") {
		t.Errorf("herdr-core was asked %q", hcRuns)
	}
	if stdin := linesOf(t, filepath.Join(ran, "stdin")); !slices.Equal(stdin, []string{"what's 'uname -s'?"}) {
		t.Errorf("what is said reached it as %q", stdin)
	}
	env := linesOf(t, filepath.Join(ran, "env"))
	for _, want := range []string{"QNTX_SAID=it's $HOME", "CLAUDE_CODE_OAUTH_TOKEN=the-plan-token", "CLAUDE_CONFIG_DIR=" + filepath.Join(home, "claude")} {
		if !slices.Contains(env, want) {
			t.Errorf("its environment holds no %q", want)
		}
	}
	if cwd := linesOf(t, filepath.Join(ran, "cwd")); cwd[0] != filepath.Join(home, "work") {
		t.Errorf("it ran in %q", cwd[0])
	}
	left, err := filepath.Glob(filepath.Join(turnsDir(home), "*"))
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range left {
		if strings.HasSuffix(file, ".sh") || strings.Contains(filepath.Base(file), "said-") {
			t.Errorf("%s was left behind, holding what the turn was handed", file)
		}
	}
}

func TestATurnHerdrCoreDoesNotTakeRunsAsBefore(t *testing.T) {
	if _, _, _, err := systemdScope("qntx-turn-test"); err != nil {
		t.Skipf("a turn apart does not run here outside herdr-core either: %v", err)
	}
	binary, _ := standIn(t, answered, 0, "")
	refuses := filepath.Join(t.TempDir(), "hc")
	if err := os.WriteFile(refuses, []byte("#!/bin/sh\necho 'no core is listening' >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	said := Said{
		Started: noted, Binary: binary, Home: t.TempDir(), Session: "s-1", Says: "what does uname -s print?",
		Model: "claude-opus-5-5", Effort: "low", Mode: "dontAsk", Apart: true, Herdr: refuses,
	}

	answer, err := said.Run(context.Background(), func(Message) {})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if answer.Text != "It printed Darwin." {
		t.Errorf("the answer is %+v", answer)
	}
	if answer.NotInHerdr == nil || !strings.Contains(answer.NotInHerdr.Error(), "no core is listening") {
		t.Errorf("why it ran outside herdr-core is %v", answer.NotInHerdr)
	}
}

func TestQuotedIsOneWordOfSh(t *testing.T) {
	if got := quoted("it's $HOME"); got != `'it'\''s $HOME'` {
		t.Errorf("quoted is %s", got)
	}
}
