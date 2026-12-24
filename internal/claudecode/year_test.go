package claudecode

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 「[Opus 5.6] What Claude Code 2.1.322 writes stands between moves of the cursor and colors.」
func TestWhatATerminalWasWrittenIsRead(t *testing.T) {
	said := "\x1b[2GPaste\x1b[8Gcode\r\n\x1b]8;id=1;https://claude.example/a?b=c\x07\x1b[38;5;246mhttps://claude.example/a?b=c\x1b[39m\x1b]8;;\x07\r\n"
	assert.Equal(t, "https://claude.example/a?b=c", word(said, "https://"))
	assert.Equal(t, "Paste code https://claude.example/a?b=c", plain(said))
	assert.Empty(t, word("sk-ant-oat01-half", tokenStarts), "a token still being written was taken")
	assert.Equal(t, "sk-ant-oat01-whole", word("sk-ant-oat01-whole\x1b[39m", tokenStarts))
}

// 「[Opus 5.6] A sign-in that never asks for a code says what was said.」
func TestASignInThatAsksForNoCodeIsSaid(t *testing.T) {
	home := t.TempDir()
	binary := filepath.Join(home, "stand-in")
	require.NoError(t, os.WriteFile(binary, []byte("#!/bin/sh\nprintf '\\033[1mNo\\033[5Gsubscription\\033[22m\\r\\n'\n"), 0o755))
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	_, err := SignIn{Binary: binary, Home: home, Login: filepath.Join(home, "login"), Year: true}.Begin(ctx)
	assert.ErrorContains(t, err, "No subscription")
}

// 「[Opus 5.6] A session's label changes with the token, and never holds it.」
func TestASessionIsLabelledByItsSignIn(t *testing.T) {
	first, second := Said{Token: "sk-ant-oat01-first"}, Said{Token: "sk-ant-oat01-second"}
	assert.Empty(t, Said{}.signIn())
	assert.Equal(t, first.signIn(), first.signIn())
	assert.NotEqual(t, first.signIn(), second.signIn())
	assert.NotContains(t, first.signIn(), "first")
}
