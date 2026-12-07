package claudecode

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	errors "github.com/teranos/sacred-error"
)

// A turn apart runs in herdr-core when the node holds one: the terminal it runs
// in is herdr-core's, and the node stopping is not the turn stopping.
//
// 「Adoption of herdr would mean not having to maintain our own harness code right?」

// herdrPidWait is how long a turn started in herdr-core is given to say its pid.
var herdrPidWait = 10 * time.Second

// inHerdr starts the turn in a terminal of herdr-core's: a script, readable by
// the node alone, sets its environment, takes what is said as stdin, prints to
// the stream, keeps its pid beside it and removes itself and what is said. ran
// is whether herdr-core was handed the turn; one it was not handed runs as
// before, and err says why.
func (s Said) inHerdr(at string, env []string, binary string, argv []string, stream, told string) (ran bool, err error) {
	var script strings.Builder
	script.WriteString("#!/bin/sh\n")
	for _, kv := range env {
		name, value, ok := strings.Cut(kv, "=")
		if !ok || name == "" || strings.ContainsAny(name, " \t\n'\"$=;") {
			continue
		}
		script.WriteString("export " + name + "=" + quoted(value) + "\n")
	}
	pid := stream + ".pid"
	script.WriteString("rm -f \"$0\"\n")
	script.WriteString("printf %s $$ > " + quoted(pid+".staged") + " && mv " + quoted(pid+".staged") + " " + quoted(pid) + "\n")
	script.WriteString("exec 0<" + quoted(told) + " 1>>" + quoted(stream) + " 2>>" + quoted(stream+".err") + "\n")
	script.WriteString("rm -f " + quoted(told) + "\n")
	script.WriteString("exec " + quoted(binary))
	for _, arg := range argv {
		script.WriteString(" " + quoted(arg))
	}
	script.WriteString("\n")

	path := strings.TrimSuffix(stream, streamExt) + ".sh"
	if err := os.WriteFile(path, []byte(script.String()), 0o700); err != nil {
		return false, errors.Wrapf(err, "the script that starts the turn in herdr-core was not written to %s", path)
	}
	hc := exec.Command(s.Herdr, "run", "--bg", "--rm", "--no-parent", "--no-notify", "--json",
		"--cwd", at, "--label", "qntx-turn="+strings.TrimSuffix(filepath.Base(stream), streamExt), "--", "/bin/sh", path)
	if said, err := hc.CombinedOutput(); err != nil {
		return false, errors.WithSecondaryError(errors.Wrapf(err, "herdr-core did not start the turn: %s", strings.TrimSpace(string(said))), os.Remove(path))
	}
	deadline := time.Now().Add(herdrPidWait)
	for _, err := os.Stat(pid); err != nil; _, err = os.Stat(pid) {
		if time.Now().After(deadline) {
			return true, errors.Newf("herdr-core was handed the turn and %s named no pid within %s", pid, herdrPidWait)
		}
		time.Sleep(followEvery)
	}
	return true, nil
}

// runInHerdr is the turn in herdr-core, followed to its end like any other
// turn apart. ran false is a turn herdr-core was not handed, and err why.
func (s Said) runInHerdr(ctx context.Context, at string, env []string, binary string, argv []string, stream, told string, each func(Message)) (answer Answer, ran bool, err error) {
	ran, err = s.inHerdr(at, env, binary, argv, stream, told)
	if !ran || err != nil {
		return Answer{}, ran, err
	}
	s.Started(stream)
	answer, err = follow(ctx, stream, func() bool { return pidRuns(stream) }, each)
	return answer, true, err
}

// quoted is value as one word of sh.
func quoted(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}
