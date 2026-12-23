package governance

import (
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func read(t *testing.T, text string) (map[string]string, error) {
	t.Helper()
	return in(fstest.MapFS{"some.pbt": {Data: []byte(text)}})
}

// "I NEED TO BE ABLE TO EDIT SYSTEM PROMPTS IN MY OBSIDIAN"
func TestWhatIsWrittenIsWhatIsTold(t *testing.T) {
	said, err := read(t, "# a \"note\" {\ncontrol {\n  name: \"a\" # after\n  msg: \"You are ${who}.\n\n# not a note, ${who}\"\n}\ncontrol { msg: `with \"quotes\"` name: \"b\" }\n")
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"a": "You are ${who}.\n\n# not a note, ${who}", "b": `with "quotes"`}, said)
	assert.Equal(t, "You are ${it}.\n\n# not a note, ${it}", filled(said["a"], []string{"who", "${it}", "it", "never"}),
		"what a value holds is said as it is")
}

func TestAControlTakenOutSaysNothing(t *testing.T) {
	assert.Empty(t, Say("no control is called this"))
}

func TestWhatDoesNotReadSaysWhere(t *testing.T) {
	for text, why := range map[string]string{
		"control {\n  name: \"a\"\n  msg: \"never closed\n}\n":                     "some.pbt:3: a quoted value is not closed",
		"control {\n  name: \"a\"\n  mgs: \"x\"\n}\n":                              "some.pbt:3: a control here has a name and a msg, and this is mgs",
		"control {\n  msg: \"x\"\n}\n":                                             "some.pbt:3: a control has no name",
		"control {\n  name: \"a\"\n":                                               "some.pbt:3: a control is not closed",
		"scope {\n}\n":                                                             "some.pbt:1: a control is what stands here, and this is scope",
		"control { name: \"a\" msg: \"x\" }\ncontrol { name: \"a\" msg: \"y\" }\n": "some.pbt:2: the control a is in some.pbt already",
	} {
		_, err := read(t, text)
		require.Error(t, err, text)
		assert.Equal(t, why, err.Error())
	}
}

// 「[Opus 5.6] The pbt that is built in reads.」
func TestThePbtHereReads(t *testing.T) {
	_, err := in(written)
	require.NoError(t, err)
}
