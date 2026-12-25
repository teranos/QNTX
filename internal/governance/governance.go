// "I NEED TO BE ABLE TO EDIT SYSTEM PROMPTS IN MY OBSIDIAN"
//
// "can i set a goal, for there not to be governance like this hardcoded into QNTX itself, instead it needs to get it from pbt"
//
// 「[Opus 5.6] Package governance holds every word QNTX itself says to an agent, as the pbt beside this file:」
// 「[Opus 5.6] a control's name is what the code asks for, its msg what the agent is told. The words are」
// 「[Opus 5.6] the person's to change there, in the vault too (ADR-049), so no test holds them to be any.」
//
// 「[Opus 5.6] What a person said to an agent is never inside a control: the code sets it beside one, so」
// 「[Opus 5.6] whatever a control is changed to, or taken out, what was said still reaches the agent.」
package governance

import (
	"embed"
	"io/fs"
	"slices"
	"strings"

	errors "github.com/teranos/sacred-error"
)

//go:embed *.pbt tools/*.pbt refusals/*.pbt
var written embed.FS

// 「[Opus 5.6] A pbt that does not read is a build that is wrong, and it does not start.」
var controls = func() map[string]string {
	read, err := in(written)
	if err != nil {
		panic(err)
	}
	return read
}()

// 「[Opus 5.6] Say is what the control called name tells an agent, each ${key} in it the value given after that」
// 「[Opus 5.6] key. A control that was taken out says nothing.」
func Say(name string, keysAndValues ...string) string { return filled(controls[name], keysAndValues) }

// 「[Opus 5.6] Together is each of said that says something, after the other.」
func Together(between string, said ...string) string {
	return strings.Join(slices.DeleteFunc(said, func(one string) bool { return one == "" }), between)
}

// 「[Opus 5.6] filled is msg with each ${key} its value. What a value holds is not looked into again.」
func filled(msg string, keysAndValues []string) string {
	pairs := slices.Clone(keysAndValues)
	for i := 0; i < len(pairs); i += 2 {
		pairs[i] = "${" + pairs[i] + "}"
	}
	return strings.NewReplacer(pairs...).Replace(msg)
}

// 「[Opus 5.6] in is every control of every pbt in files, by its name.」
func in(files fs.FS) (map[string]string, error) {
	names := []string{}
	if err := fs.WalkDir(files, ".", func(name string, entry fs.DirEntry, err error) error {
		if err == nil && !entry.IsDir() {
			names = append(names, name)
		}
		return err
	}); err != nil {
		return nil, errors.Wrap(err, "the pbt that says what agents are told was not listed")
	}
	all, from := map[string]string{}, map[string]string{}
	for _, name := range names {
		text, err := fs.ReadFile(files, name)
		if err != nil {
			return nil, errors.Wrapf(err, "%s was not read", name)
		}
		r := &reader{file: name, text: string(text)}
		for {
			control, more, err := r.control()
			if err != nil {
				return nil, err
			}
			if !more {
				break
			}
			if other, twice := from[control.name]; twice {
				return nil, r.wrong("the control " + control.name + " is in " + other + " already")
			}
			all[control.name], from[control.name] = control.msg, name
		}
	}
	return all, nil
}

type control struct{ name, msg string }

// 「[Opus 5.6] reader reads pbt as ground writes it (Ground-Code, libpbt/pbt/read.d): a # to the end of its」
// 「[Opus 5.6] line is a comment, and nothing is escaped in a quoted value or one in backticks.」
type reader struct {
	file, text string
	at         int
}

func (r *reader) wrong(what string) error {
	return errors.Newf("%s:%d: %s", r.file, 1+strings.Count(r.text[:r.at], "\n"), what)
}

func (r *reader) between() {
	for r.at < len(r.text) {
		switch r.text[r.at] {
		case ' ', '\t', '\n', '\r':
			r.at++
		case '#':
			end := strings.IndexByte(r.text[r.at:], '\n')
			if end < 0 {
				end = len(r.text) - r.at
			}
			r.at += end
		default:
			return
		}
	}
}

func (r *reader) word() string {
	from := r.at
	for r.at < len(r.text) && !strings.ContainsRune(" \t\n\r:{}\"`#", rune(r.text[r.at])) {
		r.at++
	}
	return r.text[from:r.at]
}

func (r *reader) takes(c byte) bool {
	r.between()
	if r.at >= len(r.text) || r.text[r.at] != c {
		return false
	}
	r.at++
	return true
}

func (r *reader) value() (string, error) {
	r.between()
	if r.at >= len(r.text) || (r.text[r.at] != '"' && r.text[r.at] != '`') {
		return "", r.wrong("a value stands in quotes or backticks")
	}
	end := strings.IndexByte(r.text[r.at+1:], r.text[r.at])
	if end < 0 {
		return "", r.wrong("a quoted value is not closed")
	}
	from := r.at + 1
	r.at = from + end + 1
	return r.text[from : from+end], nil
}

// 「[Opus 5.6] control is the next one; false at the end of the file.」
func (r *reader) control() (control, bool, error) {
	r.between()
	if r.at >= len(r.text) {
		return control{}, false, nil
	}
	if block := r.word(); block != "control" {
		return control{}, false, r.wrong("a control is what stands here, and this is " + block)
	}
	if !r.takes('{') {
		return control{}, false, r.wrong("a control begins with {")
	}
	var read control
	for !r.takes('}') {
		if r.at >= len(r.text) {
			return control{}, false, r.wrong("a control is not closed")
		}
		field := r.word()
		if field != "name" && field != "msg" {
			return control{}, false, r.wrong("a control here has a name and a msg, and this is " + field)
		}
		if !r.takes(':') {
			return control{}, false, r.wrong(field + " is followed by :")
		}
		value, err := r.value()
		if err != nil {
			return control{}, false, err
		}
		if field == "name" {
			read.name = value
		} else {
			read.msg = value
		}
	}
	if read.name == "" {
		return control{}, false, r.wrong("a control has no name")
	}
	return read, true, nil
}
