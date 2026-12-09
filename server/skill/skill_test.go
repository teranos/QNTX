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

// 「[Fable 5.2] A skill as a harness writes one: fields Agent Skills' table does not have, and」
// 「[Fable 5.2] its tools as a list.」
const asAHarnessWritesOne = `---
name: review
description: Review the current diff.
argument-hint: the branch to review
disable-model-invocation: true
allowed-tools:
  - Read
  - Bash(git diff:*)
paths:
  - src
  - docs
---

Read the diff, then say what is wrong with it.
`

// 「[Fable 5.2] A SKILL.md is a skill: its front matter's fields, and its body as the instructions.」
func TestFromFile_ASkillFileIsASkill(t *testing.T) {
	read, err := FromFile([]byte(pdfProcessing))
	require.NoError(t, err)
	assert.Equal(t, "pdf-processing", read.GetName())
	assert.Equal(t, "Extract PDF text, fill forms, merge files. Use when handling PDFs.", read.GetDescription())
	assert.Equal(t, "Apache-2.0", read.GetLicense())
	assert.Equal(t, map[string]string{"author": "example-org", "version": "1.0"}, read.GetMetadata())
	assert.Equal(t, "# PDF processing\n\nRun scripts/extract.py on the file.", read.GetInstructions())
	assert.Empty(t, read.GetOther())

	departs, err := Departs(read)
	require.NoError(t, err)
	assert.Empty(t, departs)
}

// "they do what they do" "we interop": what Agent Skills' table does not have
// 「[Fable 5.2] is kept as it was written, and said as a departure, not refused.」
func TestFromFile_WhatAgentSkillsDoesNotHaveIsKept(t *testing.T) {
	read, err := FromFile([]byte(asAHarnessWritesOne))
	require.NoError(t, err)
	assert.Equal(t, "review", read.GetName())
	assert.Equal(t, "Read Bash(git diff:*)", read.GetAllowedTools())
	assert.Equal(t, "the branch to review", read.GetOther()["argument-hint"])
	assert.Equal(t, "true", read.GetOther()["disable-model-invocation"])
	assert.Equal(t, "- src\n- docs", read.GetOther()["paths"])
	assert.Equal(t, "Read the diff, then say what is wrong with it.", read.GetInstructions())

	departs, err := Departs(read)
	require.NoError(t, err)
	assert.Equal(t, []string{
		"argument-hint is a field Agent Skills' table of fields does not have",
		"disable-model-invocation is a field Agent Skills' table of fields does not have",
		"paths is a field Agent Skills' table of fields does not have",
	}, departs)

	// 「[Fable 5.2] A file with no front matter is its instructions.」
	bare, err := FromFile([]byte("# Review\n\nRead the diff.\n"))
	require.NoError(t, err)
	assert.Equal(t, "# Review\n\nRead the diff.", bare.GetInstructions())
	assert.Empty(t, bare.GetName())
	written, err := File(bare)
	require.NoError(t, err)
	assert.Equal(t, "# Review\n\nRead the diff.\n", string(written))
}

// "regardless of it being a file": written as a file and read again, it is the
// 「[Fable 5.2] same skill, with what Agent Skills does not have still on it.」
func TestFile_ASkillWrittenAndReadIsTheSameSkill(t *testing.T) {
	for name, file := range map[string]string{"the specification's": pdfProcessing, "a harness's": asAHarnessWritesOne} {
		read, err := FromFile([]byte(file))
		require.NoError(t, err, name)
		read.Compatibility = "Requires Python 3.14+ and uv"

		written, err := File(read)
		require.NoError(t, err, name)
		again, err := FromFile(written)
		require.NoError(t, err, name)
		assert.True(t, proto.Equal(read, again), "%s: written as\n%s\nit read as %v", name, written, again)
	}
}

// 「[Opus 5.5] Only what cannot be read at all is refused.」
func TestFromFile_Refuses(t *testing.T) {
	for name, c := range map[string]struct{ file, says string }{
		"front matter not shut":           {"---\nname: a\ndescription: b\n", "not closed"},
		"front matter that is not YAML":   {"---\nname: [a\n---\n", "is not YAML"},
		"front matter that is not fields": {"---\n- a\n- b\n---\n", "not fields by name"},
	} {
		_, err := FromFile([]byte(c.file))
		require.Error(t, err, name)
		assert.Contains(t, err.Error(), c.says, name)
	}
}

// 「[Fable 5.2] How a skill departs from what Agent Skills takes is said in the」
// 「[Fable 5.2] specification's own words, and the skill is written all the same.」
func TestDeparts_SaysInTheSpecificationsWordsAndRefusesNothing(t *testing.T) {
	const ofName = "Max 64 characters. Lowercase letters, numbers, and hyphens only. Must not start or end with a hyphen."
	const ofDescription = "Max 1024 characters. Non-empty. Describes what the skill does and when to use it."
	for name, c := range map[string]struct {
		skill *protocol.Skill
		says  string
	}{
		"uppercase":                {&protocol.Skill{Name: "PDF-Processing", Description: "d"}, ofName},
		"starts with a hyphen":     {&protocol.Skill{Name: "-pdf", Description: "d"}, ofName},
		"two hyphens in a row":     {&protocol.Skill{Name: "pdf--processing", Description: "d"}, ofName},
		"no name":                  {&protocol.Skill{Description: "d"}, ofName},
		"a name too long":          {&protocol.Skill{Name: strings.Repeat("a", 65), Description: "d"}, ofName},
		"no description":           {&protocol.Skill{Name: "pdf"}, ofDescription},
		"a description too long":   {&protocol.Skill{Name: "pdf", Description: strings.Repeat("d", 1025)}, ofDescription},
		"a compatibility too long": {&protocol.Skill{Name: "pdf", Description: "d", Compatibility: strings.Repeat("c", 501)}, "Max 500 characters."},
	} {
		departs, err := Departs(c.skill)
		require.NoError(t, err, name)
		require.Len(t, departs, 1, name)
		assert.Contains(t, departs[0], c.says, name)

		written, err := File(c.skill)
		require.NoError(t, err, "%s is not written", name)
		again, err := FromFile(written)
		require.NoError(t, err, name)
		assert.Equal(t, c.skill.GetName(), again.GetName(), name)
		assert.Equal(t, c.skill.GetDescription(), again.GetDescription(), name)
	}
}

// 「[Fable 5.2] A signum is a skill: its name, what it is for, the words it is found by, the」
// 「[Fable 5.2] skills of OASF's taxonomy it performs, and how each sigil is asked.」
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

// 「[Fable 5.2] The one Skill held to each reference it follows: every column it names is」
// 「[Fable 5.2] the reference's, every field it names is its own, and it departs only where」
// 「[Fable 5.2] one Skill names several of OASF's.」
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
