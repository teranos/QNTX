package skill

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/teranos/QNTX/plugin/grpc/protocol"
	"github.com/teranos/QNTX/server/parity"
	"google.golang.org/protobuf/proto"
)

// 「[Fable 5.2] The specification's own example with optional fields, and a body under it.」
const pdfProcessing = `---
name: pdf-processing
description: Extract PDF text, fill forms, merge files. Use when handling PDFs.
license: Apache-2.0
metadata:
  author: example-org
  version: "1.0"
---

# PDF processing

Run scripts/extract.py on the file.
`

// A SKILL.md is a skill: its front matter's fields, and its body as the instructions.
func TestFromFile_ASkillFileIsASkill(t *testing.T) {
	read, err := FromFile([]byte(pdfProcessing))
	require.NoError(t, err)
	assert.Equal(t, "pdf-processing", read.GetName())
	assert.Equal(t, "Extract PDF text, fill forms, merge files. Use when handling PDFs.", read.GetDescription())
	assert.Equal(t, "Apache-2.0", read.GetLicense())
	assert.Equal(t, map[string]string{"author": "example-org", "version": "1.0"}, read.GetMetadata())
	assert.Equal(t, "# PDF processing\n\nRun scripts/extract.py on the file.", read.GetInstructions())
	require.NoError(t, Check(read))
}

// "regardless of it being a file": written as a file and read again, it is the same skill.
func TestFile_ASkillWrittenAndReadIsTheSameSkill(t *testing.T) {
	read, err := FromFile([]byte(pdfProcessing))
	require.NoError(t, err)
	read.Compatibility = "Requires Python 3.14+ and uv"
	read.AllowedTools = "Bash(git:*) Bash(jq:*) Read"

	written, err := File(read)
	require.NoError(t, err)
	again, err := FromFile(written)
	require.NoError(t, err)
	assert.True(t, proto.Equal(read, again), "written as\n%s\nit read as %v", written, again)
}

// What does not read as a SKILL.md is refused by what is wrong with it.
func TestFromFile_Refuses(t *testing.T) {
	for name, c := range map[string]struct{ file, says string }{
		"no front matter":                 {"# A skill\n", "opens with ---"},
		"front matter not shut":           {"---\nname: a\ndescription: b\n", "not closed"},
		"a field the table does not have": {"---\nname: a\ndescription: b\nargument-hint: c\n---\n", "argument-hint"},
	} {
		_, err := FromFile([]byte(c.file))
		require.Error(t, err, name)
		assert.Contains(t, err.Error(), c.says, name)
	}
}

// What Agent Skills does not take is refused in the specification's own words:
// its invalid examples of a name, and a skill that says nothing of itself.
func TestCheck_RefusesInTheSpecificationsWords(t *testing.T) {
	const ofName = "Max 64 characters. Lowercase letters, numbers, and hyphens only. Must not start or end with a hyphen."
	const ofDescription = "Max 1024 characters. Non-empty. Describes what the skill does and when to use it."
	for name, c := range map[string]struct {
		skill *protocol.Skill
		says  string
	}{
		"uppercase":              {&protocol.Skill{Name: "PDF-Processing", Description: "d"}, ofName},
		"starts with a hyphen":   {&protocol.Skill{Name: "-pdf", Description: "d"}, ofName},
		"two hyphens in a row":   {&protocol.Skill{Name: "pdf--processing", Description: "d"}, ofName},
		"no name":                {&protocol.Skill{Description: "d"}, ofName},
		"a name too long":        {&protocol.Skill{Name: strings.Repeat("a", 65), Description: "d"}, ofName},
		"no description":         {&protocol.Skill{Name: "pdf"}, ofDescription},
		"a description too long": {&protocol.Skill{Name: "pdf", Description: strings.Repeat("d", 1025)}, ofDescription},
		"a compatibility too long": {&protocol.Skill{Name: "pdf", Description: "d", Compatibility: strings.Repeat("c", 501)},
			"Max 500 characters."},
	} {
		err := Check(c.skill)
		require.Error(t, err, name)
		assert.Contains(t, err.Error(), c.says, name)
		_, err = File(c.skill)
		assert.Error(t, err, "%s is written as a file", name)
	}
}

// A signum is a skill: its name, what it is for, the words it is found by, the
// skills of OASF's taxonomy it performs, and how each sigil is asked.
func TestOfSignum_ASignumIsASkill(t *testing.T) {
	is := OfSignum(&protocol.Signum{
		Name:        "staands",
		Description: "Stands: a market's public pixel.",
		Tags:        []string{"analytics"},
		Oasf:        []string{"data_engineering_analytics/data_analytics/product_analytics"},
		Sigils: []*protocol.Sigil{{
			Name:  "create",
			Does:  "Create a stand in a market.",
			Takes: []*protocol.Param{{Name: "market", Required: true, Says: "The market the stand is in."}, {Name: "since", Says: "Arrivals at or after this."}},
			Http:  &protocol.Endpoint{Method: "POST", Path: "/api/staands"},
		}},
	})
	assert.Equal(t, "staands", is.GetName())
	assert.Equal(t, "Stands: a market's public pixel.", is.GetDescription())
	assert.Equal(t, []string{"analytics"}, is.GetTags())
	assert.Equal(t, []string{"data_engineering_analytics/data_analytics/product_analytics"}, is.GetOasf())
	assert.Equal(t, "## create\n\nCreate a stand in a market.\n\n`POST /api/staands`\n\n"+
		"- `market`, required: The market the stand is in.\n- `since`: Arrivals at or after this.", is.GetInstructions())

	written, err := File(is)
	require.NoError(t, err)
	again, err := FromFile(written)
	require.NoError(t, err)
	assert.Equal(t, is.GetName(), again.GetName())
	assert.Equal(t, is.GetDescription(), again.GetDescription())
	assert.Equal(t, is.GetInstructions(), again.GetInstructions())
}

// The one Skill held to each reference it follows: every column it names is
// the reference's, every field it names is its own, and it departs only where
// one Skill names several of OASF's.
func TestFollows_ASkillIsHeldToEachReference(t *testing.T) {
	signum := &protocol.Signum{Name: "skills", Follows: Follows()}
	departing := map[string][]string{"oasf": {"name"}}
	whole := map[string]string{"agentskills": parity.SkillFile}

	for _, follows := range Follows() {
		reference := follows.GetReference()
		schema, refused := parity.Reference(reference)
		require.Nil(t, refused, "%s: %s", reference, refused.GetSays())
		held, refused := parity.Hold(signum, "", reference, schema)
		require.Nil(t, refused, "%s: %s", reference, refused.GetSays())
		assert.Empty(t, held.Missing, "%s has no such column", reference)
		assert.Empty(t, held.Required, "%s requires what nothing follows", reference)

		followed := 0
		for _, clade := range held.Clades {
			for _, item := range clade.Items {
				if len(item.Followed) == 0 {
					continue
				}
				followed++
				if len(departing[reference]) > 0 {
					assert.Contains(t, departing[reference], item.Column, "%s %s.%s", reference, clade.Model, item.Column)
					assert.Len(t, item.Departs, 1, "%s %s.%s departs as %v", reference, clade.Model, item.Column, item.Departs)
					continue
				}
				assert.True(t, item.Conforms(), "%s %s.%s departs: %v", reference, clade.Model, item.Column, item.Departs)
			}
			// "regardless of it being a file": every field the file has is the Skill's.
			if clade.Model == whole[reference] {
				assert.Equal(t, 100, clade.Score(), "%s is not followed whole", clade.Model)
			}
		}
		assert.NotZero(t, followed, "%s: nothing followed", reference)
	}
}
