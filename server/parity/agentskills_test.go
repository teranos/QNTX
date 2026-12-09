package parity

import (
	"strings"
	"testing"
)

// 「[Fable 5.2] What Agent Skills says a SKILL.md holds is read from the specification」
// 「[Fable 5.2] pinned for it: the fields of its table, which of them a skill must have,」
// 「[Fable 5.2] and its body.」
func TestReference_AgentSkillsSays(t *testing.T) {
	schema, refused := Reference("agentskills")
	if refused != nil {
		t.Fatal(refused)
	}
	if len(schema.Models) != 1 {
		t.Fatalf("agentskills has %d models, and a skill is one file", len(schema.Models))
	}
	skill := modelNamed(t, schema, SkillFile)
	if skill.Says != "The SKILL.md file must contain YAML frontmatter followed by Markdown content." {
		t.Errorf("SKILL.md says %q", skill.Says)
	}
	if got := names(skill); got != "name description license compatibility metadata allowed-tools body" {
		t.Errorf("SKILL.md has %s", got)
	}
	for _, want := range []Column{
		{Name: "name", Type: "string", Required: true, Says: "Max 64 characters. Lowercase letters, numbers, and hyphens only. Must not start or end with a hyphen."},
		{Name: "description", Type: "string", Required: true, Says: "Max 1024 characters. Non-empty. Describes what the skill does and when to use it."},
		{Name: "license", Type: "string", Says: "License name or reference to a bundled license file."},
		{Name: "compatibility", Type: "string", Says: "Max 500 characters. Indicates environment requirements (intended product, system packages, network access, etc.)."},
		{Name: "metadata", Type: "map of string to string", Says: "Arbitrary key-value mapping for additional metadata (a map from string keys to string values)."},
		{Name: "allowed-tools", Type: "string", Says: "Space-separated string of pre-approved tools the skill may use. (Experimental)"},
		{Name: "body", Type: "string", Says: "The Markdown body after the frontmatter contains the skill instructions. There are no format restrictions. Write whatever helps agents perform the task effectively."},
	} {
		got := columnNamed(t, skill, want.Name)
		if got.Type != want.Type || got.Required != want.Required || got.Says != want.Says || got.List {
			t.Errorf("SKILL.md.%s is %+v, want %+v", want.Name, got, want)
		}
	}
}

// 「[Fable 5.2] A specification whose table is not the one the reader knows is the pin's to」
// 「[Fable 5.2] look at, and is named, not read as far as it goes.」
func TestParseAgentSkills_Refuses(t *testing.T) {
	const opens = "## `SKILL.md` format\n\nA file.\n\n### Frontmatter\n\n"
	const closes = "\n### Body content\n\nThe body.\n"
	for name, c := range map[string]struct{ spec, why string }{
		"no format":        {"### Frontmatter\n", "says nothing under"},
		"no front matter":  {"## `SKILL.md` format\n\nA file.\n", "has no \"### Frontmatter\""},
		"no table":         {opens + "Prose.\n" + closes, "has no table of fields"},
		"another heading":  {opens + "| Field | Needed |\n|-|-|\n| `name` | Yes |\n" + closes, "heads its table of fields"},
		"a short row":      {opens + "| Field | Required | Constraints |\n|-|-|-|\n| `name` | Yes |\n" + closes, "a row of 2 cells"},
		"required perhaps": {opens + "| Field | Required | Constraints |\n|-|-|-|\n| `name` | Maybe | Words. |\n" + closes, "required \"Maybe\""},
		"no body":          {opens + "| Field | Required | Constraints |\n|-|-|-|\n| `name` | Yes | Words. |\n", "says nothing under \"### Body content\""},
	} {
		if _, err := ParseAgentSkills("spec", []byte(c.spec)); err == nil || !strings.Contains(err.Error(), c.why) {
			t.Errorf("%s: err is %v, want one saying %q", name, err, c.why)
		}
	}
}
