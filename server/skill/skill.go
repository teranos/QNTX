// "i want the skill as a proper abstraction"
// "a proper one" "one that is final" "forever"
// "so its still mostly the same damn thing" "regardless of it being a file"
// "in QNTX, QNTX owned"
// "i dont want to prescribe how people do things or program or think what a skill is"
// "they do what they do" "we interop"

// 「[Fable 5.2] Package skill is how a thing becomes a protocol.Skill and how a Skill is written」
// 「[Fable 5.2] out: a signum is one, a SKILL.md is one, and a Skill is written as a SKILL.md.」
// 「[Fable 5.2] The shape is protocol.Skill and nothing else (skill.proto). What is read is」
// 「[Fable 5.2] kept whole, and how it departs from a reference is measured, not refused.」
package skill

import (
	"bytes"
	"fmt"
	"maps"
	"slices"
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

// 「[Fable 5.2] fence is the line the front matter of a SKILL.md stands between.」
const fence = "---"

// 「[Fable 5.2] FromFile is a SKILL.md as a skill, whoever wrote it and however. A field Agent」
// 「[Fable 5.2] Skills has is the Skill's field of that name, and its body is the instructions.」
// 「[Fable 5.2] A field Agent Skills does not have is kept as it was written, in other. A file」
// 「[Fable 5.2] with no front matter is its instructions. Only what cannot be read at all is」
// 「[Fable 5.2] refused: front matter that is not closed, or is not YAML's fields by name.」
func FromFile(raw []byte) (*protocol.Skill, error) {
	whole := strings.ReplaceAll(string(raw), "\r\n", "\n")
	lines := strings.Split(whole, "\n")
	if strings.TrimSpace(lines[0]) != fence {
		return &protocol.Skill{Instructions: strings.TrimSpace(whole)}, nil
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

	read := &protocol.Skill{Instructions: strings.TrimSpace(strings.Join(lines[closes+1:], "\n"))}
	var front yaml.Node
	if err := yaml.Unmarshal([]byte(strings.Join(lines[1:closes], "\n")), &front); err != nil {
		return nil, errors.Wrapf(err, "the front matter of the %s is not YAML", parity.SkillFile)
	}
	if len(front.Content) == 0 {
		return read, nil
	}
	fields := front.Content[0]
	if fields.Kind != yaml.MappingNode {
		return nil, errors.Newf("the front matter of the %s is not fields by name", parity.SkillFile)
	}
	for i := 0; i+1 < len(fields.Content); i += 2 {
		key, value := fields.Content[i].Value, fields.Content[i+1]
		switch {
		case value.Kind == yaml.ScalarNode && key == "name":
			read.Name = value.Value
		case value.Kind == yaml.ScalarNode && key == "description":
			read.Description = value.Value
		case value.Kind == yaml.ScalarNode && key == "license":
			read.License = value.Value
		case value.Kind == yaml.ScalarNode && key == "compatibility":
			read.Compatibility = value.Value
		case value.Kind == yaml.ScalarNode && key == "allowed-tools":
			read.AllowedTools = value.Value
		case key == "allowed-tools" && listOfText(value):
			// 「[Fable 5.2] Written as a list by some: the same tools, one after the other.」
			var tools []string
			for _, tool := range value.Content {
				tools = append(tools, tool.Value)
			}
			read.AllowedTools = strings.Join(tools, " ")
		case key == "metadata" && value.Kind == yaml.MappingNode:
			read.Metadata = map[string]string{}
			for j := 0; j+1 < len(value.Content); j += 2 {
				said := value.Content[j+1].Value
				if value.Content[j+1].Kind != yaml.ScalarNode {
					written, err := asWritten(value.Content[j+1])
					if err != nil {
						return nil, errors.Wrapf(err, "metadata's %s in the %s", value.Content[j].Value, parity.SkillFile)
					}
					said = written
				}
				read.Metadata[value.Content[j].Value] = said
			}
		default:
			written, err := asWritten(value)
			if err != nil {
				return nil, errors.Wrapf(err, "%s in the front matter of the %s", key, parity.SkillFile)
			}
			if read.Other == nil {
				read.Other = map[string]string{}
			}
			read.Other[key] = written
		}
	}
	return read, nil
}

// 「[Fable 5.2] listOfText is whether a value is a list of single values.」
func listOfText(value *yaml.Node) bool {
	if value.Kind != yaml.SequenceNode {
		return false
	}
	for _, item := range value.Content {
		if item.Kind != yaml.ScalarNode {
			return false
		}
	}
	return true
}

// 「[Fable 5.2] asWritten is a value as YAML writes it, so what it was is what is written back.」
func asWritten(value *yaml.Node) (string, error) {
	written, err := yaml.Marshal(value)
	if err != nil {
		return "", errors.Wrap(err, "did not write as YAML")
	}
	return strings.TrimRight(string(written), "\n"), nil
}

// 「[Fable 5.2] text is one value of a field, as text.」
func text(value string) *yaml.Node {
	node := &yaml.Node{}
	node.SetString(value)
	return node
}

// 「[Fable 5.2] File is a skill written as a SKILL.md: what Agent Skills has a field for, then」
// 「[Fable 5.2] what its source said beside that, as it was written, and its instructions as the」
// 「[Fable 5.2] body. It is written whether or not Agent Skills would take it: Departs says how」
// 「[Fable 5.2] it departs. A skill that says nothing but its instructions is only its body. The」
// 「[Fable 5.2] file has no field for tags, examples, oasf or the modes, so they are not in it.」
func File(s *protocol.Skill) ([]byte, error) {
	front := &yaml.Node{Kind: yaml.MappingNode}
	said := func(key, value string) {
		if value != "" {
			front.Content = append(front.Content, text(key), text(value))
		}
	}
	said("name", s.GetName())
	said("description", s.GetDescription())
	said("license", s.GetLicense())
	said("compatibility", s.GetCompatibility())
	if len(s.GetMetadata()) > 0 {
		metadata := &yaml.Node{Kind: yaml.MappingNode}
		for _, key := range slices.Sorted(maps.Keys(s.GetMetadata())) {
			metadata.Content = append(metadata.Content, text(key), text(s.GetMetadata()[key]))
		}
		front.Content = append(front.Content, text("metadata"), metadata)
	}
	said("allowed-tools", s.GetAllowedTools())
	for _, key := range slices.Sorted(maps.Keys(s.GetOther())) {
		// 「[Fable 5.2] What was kept as it was written is written back as it was.」
		value := text(s.GetOther()[key])
		var was yaml.Node
		if err := yaml.Unmarshal([]byte(s.GetOther()[key]), &was); err == nil && len(was.Content) == 1 {
			value = was.Content[0]
		}
		front.Content = append(front.Content, text(key), value)
	}

	instructions := s.GetInstructions()
	if len(front.Content) == 0 {
		return []byte(instructions + "\n"), nil
	}
	var fields bytes.Buffer
	encoder := yaml.NewEncoder(&fields)
	encoder.SetIndent(2)
	err := encoder.Encode(front)
	if err == nil {
		err = encoder.Close()
	}
	if err != nil {
		return nil, errors.Wrapf(err, "the skill %s did not write as front matter", s.GetName())
	}
	file := fence + "\n" + fields.String() + fence + "\n"
	if instructions != "" {
		file += "\n" + instructions + "\n"
	}
	return []byte(file), nil
}

// 「[Fable 5.2] Departs is how a skill departs from what Agent Skills takes: by what the pinned」
// 「[Fable 5.2] specification says of name, description and compatibility, each in the」
// 「[Fable 5.2] specification's own words, and each field its table does not have. It measures」
// 「[Fable 5.2] and refuses nothing: none is a skill Agent Skills takes as it is.」
func Departs(s *protocol.Skill) ([]string, error) {
	schema, refused := parity.Reference("agentskills")
	if refused != nil {
		return nil, errors.Newf("Agent Skills as pinned did not read: %s", refused.GetSays())
	}
	says := map[string]string{}
	for _, model := range schema.Models {
		for _, column := range model.Columns {
			says[column.Name] = column.Says
		}
	}
	var departs []string
	depart := func(field, value, how string) {
		departs = append(departs, fmt.Sprintf("%s is %q, which %s. Agent Skills says of %s: %s", field, value, how, field, says[field]))
	}

	name := s.GetName()
	switch {
	case name == "":
		depart("name", name, "is empty")
	case utf8.RuneCountInString(name) > 64:
		depart("name", name, "is longer than 64 characters")
	case strings.HasPrefix(name, "-") || strings.HasSuffix(name, "-"):
		depart("name", name, "starts or ends with a hyphen")
	case strings.Contains(name, "--"):
		depart("name", name, "holds two hyphens in a row")
	}
	for _, r := range name {
		if r == '-' || unicode.IsDigit(r) || (unicode.IsLetter(r) && unicode.ToLower(r) == r) {
			continue
		}
		depart("name", name, "holds "+string(r)+", which is no lowercase letter, number or hyphen")
		break
	}

	switch description := s.GetDescription(); {
	case description == "":
		depart("description", description, "is empty")
	case utf8.RuneCountInString(description) > 1024:
		depart("description", description, "is longer than 1024 characters")
	}
	if compatibility := s.GetCompatibility(); utf8.RuneCountInString(compatibility) > 500 {
		depart("compatibility", compatibility, "is longer than 500 characters")
	}
	for _, key := range slices.Sorted(maps.Keys(s.GetOther())) {
		departs = append(departs, key+" is a field Agent Skills' table of fields does not have")
	}
	return departs, nil
}
