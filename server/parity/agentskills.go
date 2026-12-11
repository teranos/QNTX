package parity

import (
	"path"
	"strings"

	"github.com/teranos/QNTX/plugin/grpc/protocol"
	errors "github.com/teranos/sacred-error"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// "https://agentskills.io/specification"
// "choose a version"
// "pin it"
// "in QNTX, QNTX owned"
//
// 「[Fable 5.2] Agent Skills specifies a skill in prose and one table: the fields of a」
// 「[Fable 5.2] SKILL.md's front matter, whether each is required, and what it may be.」

// 「[Fable 5.2] SkillFile is the one model of the reference: the file a skill's directory」
// 「[Fable 5.2] holds. Its columns are the front matter's fields, then body.」
const SkillFile = "SKILL.md"

// 「[Fable 5.2] ParseAgentSkills reads the specification as the model SKILL.md: a column」
// 「[Fable 5.2] per row of the table under "Frontmatter", saying what the table says of it,」
// 「[Fable 5.2] and body, saying what "Body content" opens with. path is only where it says」
// 「[Fable 5.2] the specification came from.」
func ParseAgentSkills(path string, raw []byte) ([]Model, error) {
	lines := strings.Split(string(raw), "\n")
	model := Model{Name: SkillFile, Says: paragraphUnder(lines, "## `SKILL.md` format")}
	if model.Says == "" {
		return nil, errors.Newf("%s says nothing under \"## `SKILL.md` format\"", path)
	}

	at := headed(lines, "### Frontmatter")
	if at < 0 {
		return nil, errors.Newf("%s has no \"### Frontmatter\", where the fields of a skill are", path)
	}
	var rows [][]string
	for _, line := range lines[at+1:] {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "|") {
			if len(rows) > 0 {
				break
			}
			if strings.HasPrefix(line, "#") {
				break
			}
			continue
		}
		cells := strings.Split(strings.Trim(line, "|"), "|")
		for i := range cells {
			cells[i] = strings.TrimSpace(cells[i])
		}
		rows = append(rows, cells)
	}
	if len(rows) < 3 {
		return nil, errors.Newf("%s has no table of fields under \"### Frontmatter\"", path)
	}
	if strings.Join(rows[0], " | ") != "Field | Required | Constraints" {
		return nil, errors.Newf("%s heads its table of fields %q, and the reader knows Field | Required | Constraints", path, strings.Join(rows[0], " | "))
	}
	for _, row := range rows[2:] {
		if len(row) != 3 {
			return nil, errors.Newf("%s has a row of %d cells in its table of fields: %s", path, len(row), strings.Join(row, " | "))
		}
		column := Column{Name: strings.Trim(row[0], "`"), Type: "string", Says: unticked(row[2])}
		switch row[1] {
		case "Yes":
			column.Required = true
		case "No":
		default:
			return nil, errors.Newf("%s says %s is required %q, and the reader knows Yes and No", path, column.Name, row[1])
		}
		// 「[Fable 5.2] The table has no column for a field's type. Each field is text, but」
		// 「[Fable 5.2] the one it says is a map of text to text.」
		if strings.Contains(row[2], "a map from string keys to string values") {
			column.Type = "map of string to string"
		}
		model.Columns = append(model.Columns, column)
	}

	body := Column{Name: "body", Type: "string", Says: paragraphUnder(lines, "### Body content")}
	if body.Says == "" {
		return nil, errors.Newf("%s says nothing under \"### Body content\"", path)
	}
	model.Columns = append(model.Columns, body)
	return []Model{model}, nil
}

// 「[Fable 5.2] headed is the line a heading stands on, or -1.」
func headed(lines []string, heading string) int {
	for i, line := range lines {
		if strings.TrimSpace(line) == heading {
			return i
		}
	}
	return -1
}

// 「[Fable 5.2] paragraphUnder is the first paragraph under a heading, as prose.」
func paragraphUnder(lines []string, heading string) string {
	at := headed(lines, heading)
	if at < 0 {
		return ""
	}
	var said []string
	for _, line := range lines[at+1:] {
		line = strings.TrimSpace(line)
		if line == "" {
			if len(said) > 0 {
				break
			}
			continue
		}
		if strings.HasPrefix(line, "#") {
			break
		}
		said = append(said, line)
	}
	return unticked(strings.Join(said, " "))
}

// 「[Fable 5.2] unticked is Markdown's words without the backticks that mark code in them.」
func unticked(said string) string {
	return strings.ReplaceAll(said, "`", "")
}

// 「[Fable 5.2] agentSkillsAt is the specification pinned in dir as a reference.」
func agentSkillsAt(dir, file string) (Schema, *protocol.Refusal) {
	at := path.Join(dir, file)
	raw, err := pinned.ReadFile(at)
	if err != nil {
		return Schema{}, failed("%s did not read: %v", at, err)
	}
	models, err := ParseAgentSkills(at, raw)
	if err != nil {
		return Schema{}, failed("%v", err)
	}
	return Schema{Models: models, fits: agentSkillsFits}, nil
}

// 「[Fable 5.2] agentSkillsFits is whether a field of a kind can be held in a field of a」
// 「[Fable 5.2] skill: each is text, and a map's values are text.」
func agentSkillsFits(kind protoreflect.Kind, _ Column) bool {
	return kind == protoreflect.StringKind
}
