package claudecode

import (
	"context"
	"os/exec"
	"strings"
	"time"

	errors "github.com/teranos/sacred-error"
)

// "Do you want me to build that next, so a namespace logs in once a year instead of once a month?" "yes"
//
// 「[Opus 5.6] `claude setup-token` is Claude Code's own flow for a token that lasts a year:」
// 「[Opus 5.6] the same URL to sign in at and code handed back as `claude auth login`, in a」
// 「[Opus 5.6] terminal. It keeps the token nowhere and prints it once.」

const (
	// 「[Opus 5.6] tokenStarts is how a Claude token starts, and refusedStarts how a refused code is said.」
	tokenStarts   = "sk-ant-oat"
	refusedStarts = "OAuth error"
	// 「[Opus 5.6] asksForCode ends the line that asks for the code.」
	asksForCode = "prompted"
)

const (
	urlWithin   = time.Minute
	tokenWithin = time.Minute
)

// 「[Opus 5.6] beginYear starts the sign-in that ends in a token, and reads until it asks for the code.」
func (s SignIn) beginYear(ctx context.Context) (*SigningIn, error) {
	binary, argv, err := Invocation(s.Binary, []string{"setup-token"})
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, binary, argv...)
	cmd.Dir, cmd.Env = s.Home, append(environment(s.Home, s.Login, ""), "TERM=xterm-256color")
	year, err := inTerminal(cmd)
	if err != nil {
		return nil, err
	}
	in := &SigningIn{year: year}
	if !year.until(urlWithin, func(said string) bool {
		in.URL = word(said, "https://")
		return in.URL != "" && strings.Contains(said, asksForCode)
	}) {
		said := plain(year.wrote())
		return nil, errors.WithSecondaryError(errors.Newf("Claude Code asked for no code to a sign-in URL, saying: %s", said), in.Abandon())
	}
	return in, nil
}

// 「[Opus 5.6] finishYear hands the code over and reads the token.」
func (in *SigningIn) finishYear(code string) error {
	if err := in.year.typed(code); err != nil {
		return errors.WithSecondaryError(err, in.Abandon())
	}
	in.year.until(tokenWithin, func(said string) bool {
		in.Token = word(said, tokenStarts)
		return in.Token != "" || strings.Contains(said, refusedStarts)
	})
	if in.Token != "" {
		// 「[Opus 5.6] The token is made and in hand: a terminal that did not close takes nothing from it.」
		return in.Abandon()
	}
	// 「[Opus 5.6] The rest of the refusal's line is let arrive.」
	in.year.until(time.Second, func(string) bool { return false })
	said := in.year.wrote()
	if at := strings.Index(said, refusedStarts); at >= 0 {
		said = said[at:]
	}
	return errors.WithSecondaryError(errors.Newf("Claude Code gave no token for the code, saying: %s", plain(said)), in.Abandon())
}
