package comet

import (
	"os"
	"path/filepath"
	"strings"

	errors "github.com/teranos/sacred-error"
)

// "nothing about ground or mycelia or laye or QNTX demands it to be custom compiled for their standard users"
//
// 「[Fable 5.2] Where mycelia puts ground on this machine (Builder.Put), an agent runs under the ground that」
// 「[Fable 5.2] was put, and the node compiles none of it. On q one merge into ground's main was a compile from」
// 「[Fable 5.2] 18:49 to 19:12, at 1.4G of its 2G (2026-12-17). An agent's own rituals are still built here.」

// 「[Fable 5.2] groundPut is the ground mycelia put: its commit, and where its binaries are. Both are read」
// 「[Fable 5.2] through the link once, so every binary is of one commit while mycelia moves it.」
func (b Builder) groundPut() (commit, bin string, err error) {
	tree, err := filepath.EvalSymlinks(filepath.Join(b.Put, "current"))
	if err != nil {
		return "", "", errors.Wrapf(err, "mycelia has put no ground at %s yet", b.Put)
	}
	said, err := os.ReadFile(filepath.Join(tree, "commit"))
	if err != nil {
		return "", "", errors.Wrapf(err, "the ground put at %s does not say its commit", tree)
	}
	if commit = strings.TrimSpace(string(said)); commit == "" {
		return "", "", errors.Newf("the ground put at %s says an empty commit", tree)
	}
	bin = filepath.Join(tree, "bin")
	for _, name := range engineBinaries {
		if _, err := os.Stat(filepath.Join(bin, name)); err != nil {
			return "", "", errors.Wrapf(err, "the ground put at %s holds no %s", tree, name)
		}
	}
	return commit, bin, nil
}

// 「[Opus 5.6] CommitPut is the commit of the ground mycelia put last, and empty where it has put none.」
func (b Builder) CommitPut() string {
	if b.Put == "" {
		return ""
	}
	commit, _, err := b.groundPut()
	if err != nil {
		return ""
	}
	return commit
}

// 「[Fable 5.2] putCommitFile says, beside an agent's ground, which commit it is of.」
func putCommitFile(home string) string { return AgentGround(home) + ".commit" }

// 「[Fable 5.2] PutStands is whether the agent in home runs under the ground mycelia put last. Not standing,」
// 「[Fable 5.2] it says why, and the agent is given that one. Where none has been put, the one it has stays.」
func (b Builder) PutStands(home string) error {
	if b.Put == "" {
		return nil
	}
	commit, _, err := b.groundPut()
	if err != nil {
		return nil
	}
	held, err := os.ReadFile(putCommitFile(home))
	if err != nil {
		return errors.Wrapf(err, "the agent's ground is not the one mycelia put, %s", short(commit))
	}
	if string(held) != commit {
		return errors.Newf("mycelia put ground %s, and the agent's is %s", short(commit), short(string(held)))
	}
	return nil
}

// 「[Fable 5.2] keepPut says which commit the agent's ground is of, once all it runs with is kept.」
func (b Builder) keepPut(home, commit string) error {
	if commit == "" {
		return nil
	}
	return errors.Wrapf(os.WriteFile(putCommitFile(home), []byte(commit), 0o644),
		"which commit the ground in %s is of was not written beside it", home)
}
