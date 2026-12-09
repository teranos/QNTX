// "i want the skill as a proper abstraction"
// "a proper one" "one that is final" "forever"
// "so its still mostly the same damn thing" "regardless of it being a file"
// "in QNTX, QNTX owned"

// 「[Fable 5.2] Package skill is how a thing becomes a protocol.Skill and how a Skill is written」
// 「[Fable 5.2] out: a signum is one, a SKILL.md is one, and a Skill is written as a SKILL.md.」
// 「[Fable 5.2] The shape is protocol.Skill and nothing else (skill.proto).」
package skill

import (
	"bytes"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/teranos/QNTX/plugin/grpc/protocol"
	"github.com/teranos/QNTX/server/parity"
	errors "github.com/teranos/sacred-error"
	"gopkg.in/yaml.v3"
)

// 「[Fable 5.2] Follows is which column of each reference each field of a Skill is: A2A's」
// 「[Fable 5.2] AgentSkill, OASF's Skill, and Agent Skills' SKILL.md. One Skill names several」
// 「[Fable 5.2] of OASF's, so oasf departs from the one name OASF's Skill holds.」
func Follows() []*protocol.Follows {
	return []*protocol.Follows{
		{Reference: "a2a", Columns: []*protocol.Corresponds{
			{Field: "protocol.Skill.name", Column: "AgentSkill.id"},
			{Field: "protocol.Skill.name", Column: "AgentSkill.name"},
			{Field: "protocol.Skill.description", Column: "AgentSkill.description"},
			{Field: "protocol.Skill.tags", Column: "AgentSkill.tags"},
			{Field: "protocol.Skill.examples", Column: "AgentSkill.examples"},
			{Field: "protocol.Skill.input_modes", Column: "AgentSkill.input_modes"},
			{Field: "protocol.Skill.output_modes", Column: "AgentSkill.output_modes"},
		}},
		{Reference: "oasf", Columns: []*protocol.Corresponds{
			{Field: "protocol.Skill.oasf", Column: "Skill.name"},
		}},
		{Reference: "agentskills", Columns: []*protocol.Corresponds{
			{Field: "protocol.Skill.name", Column: parity.SkillFile + ".name"},
			{Field: "protocol.Skill.description", Column: parity.SkillFile + ".description"},
			{Field: "protocol.Skill.license", Column: parity.SkillFile + ".license"},
			{Field: "protocol.Skill.compatibility", Column: parity.SkillFile + ".compatibility"},
			{Field: "protocol.Skill.metadata", Column: parity.SkillFile + ".metadata"},
			{Field: "protocol.Skill.allowed_tools", Column: parity.SkillFile + ".allowed-tools"},
			{Field: "protocol.Skill.instructions", Column: parity.SkillFile + ".body"},
		}},
	}
}

// 「[Fable 5.2] OfSignum is a signum as a skill: its name, what it is for, the words it is」
// 「[Fable 5.2] found by, the skills of OASF's taxonomy it performs, and how each of its sigils」
// 「[Fable 5.2] is asked.」
func OfSignum(signum *protocol.Signum) *protocol.Skill {
	var how strings.Builder
	for _, sigil := range signum.GetSigils() {
		if how.Len() > 0 {
			how.WriteString("\n")
		}
		how.WriteString("## " + sigil.GetName() + "\n\n")
		how.WriteString(sigil.GetDoes() + "\n\n")
		how.WriteString("`" + sigil.GetHttp().GetMethod() + " " + sigil.GetHttp().GetPath() + "`\n")
		if len(sigil.GetTakes()) > 0 {
			how.WriteString("\n")
		}
		for _, param := range sigil.GetTakes() {
			required := ""
			if param.GetRequired() {
				required = ", required"
			}
			how.WriteString("- `" + param.GetName() + "`" + required + ": " + param.GetSays() + "\n")
		}
	}
	return &protocol.Skill{
		Name:         signum.GetName(),
		Description:  signum.GetDescription(),
		Tags:         signum.GetTags(),
		Oasf:         signum.GetOasf(),
		Instructions: strings.TrimSpace(how.String()),
	}
}

// 「[Fable 5.2] frontMatter is the fields of a SKILL.md's front matter, in the order Agent」
// 「[Fable 5.2] Skills' table has them. A field the table does not have does not read.」
type frontMatter struct {
	Name          string            `yaml:"name"`
	Description   string            `yaml:"description"`
	License       string            `yaml:"license,omitempty"`
	Compatibility string            `yaml:"compatibility,omitempty"`
	Metadata      map[string]string `yaml:"metadata,omitempty"`
	AllowedTools  string            `yaml:"allowed-tools,omitempty"`
}

// 「[Fable 5.2] fence is the line the front matter of a SKILL.md stands between.」
const fence = "---"

// 「[Fable 5.2] FromFile is a SKILL.md as a skill: its front matter's fields, and its body」
// 「[Fable 5.2] as the instructions. It reads what is written and holds it to nothing: Check」
// 「[Fable 5.2] says whether it is a skill Agent Skills takes.」
func FromFile(raw []byte) (*protocol.Skill, error) {
	lines := strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n")
	if strings.TrimSpace(lines[0]) != fence {
		return nil, errors.Newf("a %s opens with %s, and this one opens with %q", parity.SkillFile, fence, lines[0])
	}
	closes := -1
	for i, line := range lines[1:] {
		if strings.TrimSpace(line) == fence {
			closes = i + 1
			break
		}
	}
	if closes < 0 {
		return nil, errors.Newf("the front matter of the %s is not closed by a second %s", parity.SkillFile, fence)
	}

	var front frontMatter
	decoder := yaml.NewDecoder(strings.NewReader(strings.Join(lines[1:closes], "\n")))
	decoder.KnownFields(true)
	if err := decoder.Decode(&front); err != nil {
		return nil, errors.Wrapf(err, "the front matter of the %s did not read as the fields Agent Skills has", parity.SkillFile)
	}
	return &protocol.Skill{
		Name:          front.Name,
		Description:   front.Description,
		License:       front.License,
		Compatibility: front.Compatibility,
		Metadata:      front.Metadata,
		AllowedTools:  front.AllowedTools,
		Instructions:  strings.TrimSpace(strings.Join(lines[closes+1:], "\n")),
	}, nil
}

// 「[Fable 5.2] File is a skill written as a SKILL.md, once Check finds nothing: what Agent」
// 「[Fable 5.2] Skills has a field for is written, and its instructions are the body. The file」
// 「[Fable 5.2] has no field for tags, examples, oasf or the modes, so they are not in it.」
func File(s *protocol.Skill) ([]byte, error) {
	if err := Check(s); err != nil {
		return nil, err
	}
	var front bytes.Buffer
	encoder := yaml.NewEncoder(&front)
	encoder.SetIndent(2)
	err := encoder.Encode(frontMatter{
		Name:          s.GetName(),
		Description:   s.GetDescription(),
		License:       s.GetLicense(),
		Compatibility: s.GetCompatibility(),
		Metadata:      s.GetMetadata(),
		AllowedTools:  s.GetAllowedTools(),
	})
	if err == nil {
		err = encoder.Close()
	}
	if err != nil {
		return nil, errors.Wrapf(err, "the skill %s did not write as front matter", s.GetName())
	}
	file := fence + "\n" + front.String() + fence + "\n"
	if s.GetInstructions() != "" {
		file += "\n" + s.GetInstructions() + "\n"
	}
	return []byte(file), nil
}

// 「[Fable 5.2] Check is whether a skill is one Agent Skills takes, by what the pinned」
// 「[Fable 5.2] specification says of name, description and compatibility. What it refuses it」
// 「[Fable 5.2] refuses in the specification's own words.」
func Check(s *protocol.Skill) error {
	schema, refused := parity.Reference("agentskills")
	if refused != nil {
		return errors.Newf("Agent Skills as pinned did not read: %s", refused.GetSays())
	}
	says := map[string]string{}
	for _, model := range schema.Models {
		for _, column := range model.Columns {
			says[column.Name] = column.Says
		}
	}
	departs := func(field, value, how string) error {
		return errors.Newf("%s is %q, which %s. Agent Skills says of %s: %s", field, value, how, field, says[field])
	}

	name := s.GetName()
	switch {
	case name == "":
		return departs("name", name, "is empty")
	case utf8.RuneCountInString(name) > 64:
		return departs("name", name, "is longer than 64 characters")
	case strings.HasPrefix(name, "-") || strings.HasSuffix(name, "-"):
		return departs("name", name, "starts or ends with a hyphen")
	case strings.Contains(name, "--"):
		return departs("name", name, "holds two hyphens in a row")
	}
	for _, r := range name {
		if r == '-' || unicode.IsDigit(r) || (unicode.IsLetter(r) && unicode.ToLower(r) == r) {
			continue
		}
		return departs("name", name, "holds "+string(r)+", which is no lowercase letter, number or hyphen")
	}

	switch description := s.GetDescription(); {
	case description == "":
		return departs("description", description, "is empty")
	case utf8.RuneCountInString(description) > 1024:
		return departs("description", description, "is longer than 1024 characters")
	}
	if compatibility := s.GetCompatibility(); utf8.RuneCountInString(compatibility) > 500 {
		return departs("compatibility", compatibility, "is longer than 500 characters")
	}
	return nil
}
