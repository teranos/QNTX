package server

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/teranos/QNTX/plugin/grpc/protocol"
	"github.com/teranos/QNTX/server/sigil"
	"github.com/teranos/QNTX/server/skill"
)

// Skills is a signum, said in full, and what it follows is what a Skill follows.
func TestSkillsIsASignum(t *testing.T) {
	answered, err := answeredOf(bareNode().skillsSignum())
	require.NoError(t, err)
	require.NoError(t, answered.Check())

	var references []string
	for _, follows := range answered.GetFollows() {
		references = append(references, follows.GetReference())
	}
	assert.Equal(t, []string{"a2a", "oasf", "agentskills"}, references)
}

// read gives a SKILL.md as the Skill it is, and refuses what is no SKILL.md.
func TestSkillsReadGivesTheSkillAFileIs(t *testing.T) {
	signum := bareNode().skillsSignum()
	answer, refused := signum.Answers["read"](context.Background(), sigil.Sent{
		"file": "---\nname: dqurl\ndescription: Requests to a QNTX node, signed.\n---\n\n`dqurl NODE /PATH` signs one request.\n"})
	require.Nil(t, refused, "%s", refused.GetSays())
	read, is := answer.(*protocol.Skill)
	require.True(t, is, "read answered %T", answer)
	assert.Equal(t, "dqurl", read.GetName())
	assert.Equal(t, "Requests to a QNTX node, signed.", read.GetDescription())
	assert.Equal(t, "`dqurl NODE /PATH` signs one request.", read.GetInstructions())
	holds(t, signum, "read", answer)

	_, refused = signum.Answers["read"](context.Background(), sigil.Sent{"file": "# no front matter"})
	require.NotNil(t, refused)
	assert.Equal(t, sigil.Invalid, refused.GetWhy())
	assert.Equal(t, "file", refused.GetParam())
}

// "so its still mostly the same damn thing" "regardless of it being a file":
// every signum the node serves is a skill, and one that says what it is for is
// written as a SKILL.md that reads back as the same skill.
func TestEverySignumTheNodeServesIsASkill(t *testing.T) {
	srv, _ := linkedServer(t)
	signum := srv.skillsSignum()

	answer, refused := signum.Answers["list"](context.Background(), nil)
	require.Nil(t, refused, "%s", refused.GetSays())
	listed, is := answer.(*protocol.Skills)
	require.True(t, is, "list answered %T", answer)
	byName := map[string]*protocol.Skill{}
	for _, held := range listed.GetSkills() {
		byName[held.GetName()] = held
	}
	for _, served := range srv.checkedSigna() {
		assert.Contains(t, byName, served.GetName())
	}
	require.Contains(t, byName, "staands")
	holds(t, signum, "list", answer)

	answer, refused = signum.Answers["file"](context.Background(), sigil.Sent{"name": "staands"})
	require.Nil(t, refused, "%s", refused.GetSays())
	written, is := answer.(*protocol.SkillFile)
	require.True(t, is, "file answered %T", answer)
	again, err := skill.FromFile([]byte(written.GetFile()))
	require.NoError(t, err)
	assert.Equal(t, byName["staands"].GetName(), again.GetName())
	assert.Equal(t, byName["staands"].GetDescription(), again.GetDescription())
	assert.Equal(t, byName["staands"].GetInstructions(), again.GetInstructions())
	holds(t, signum, "file", answer)

	_, refused = signum.Answers["file"](context.Background(), sigil.Sent{"name": "nosuch"})
	require.NotNil(t, refused)
	assert.Equal(t, sigil.NotFound, refused.GetWhy())
}
