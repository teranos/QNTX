package server

import (
	"context"
	"net/http"
	"strings"

	"github.com/teranos/QNTX/internal/governance"
	"github.com/teranos/QNTX/plugin/grpc/protocol"
	"github.com/teranos/QNTX/server/sigil"
	"github.com/teranos/QNTX/server/skill"
)

// "i want the skill as a proper abstraction"
// "so its still mostly the same damn thing" "regardless of it being a file"
//
// 「[Fable 5.2] Skills is the node's skills, each a protocol.Skill: one per signum it serves,」
// 「[Fable 5.2] and any SKILL.md read as the same thing. What a Skill follows is declared」
// 「[Fable 5.2] here, so the parity sigil holds it to A2A, OASF and Agent Skills.」

func (s *QNTXServer) skillsSignum() sigil.Signum {
	return sigil.Signum{
		Signum: &protocol.Signum{
			Name:        "skills",
			Description: governance.Say("skills"),
			Tags:        []string{"skills", "agent skills"},
			Follows:     skill.Follows(),
			Sigils: []*protocol.Sigil{
				{
					Name:   "list",
					Does:   governance.Say("skills-list"),
					Answer: "protocol.Skills",
					Http:   &protocol.Endpoint{Method: http.MethodGet, Path: "/api/skills"},
				},
				{
					Name:   "file",
					Does:   governance.Say("skills-file"),
					Takes:  []*protocol.Param{{Name: "name", Required: true, Says: governance.Say("skills-file-name")}},
					Answer: "protocol.SkillFile",
					Http:   &protocol.Endpoint{Method: http.MethodGet, Path: "/api/skills/file"},
				},
				{
					Name:   "read",
					Does:   governance.Say("skills-read"),
					Takes:  []*protocol.Param{{Name: "file", Required: true, Says: governance.Say("skills-read-file")}},
					Answer: "protocol.Skill",
					Http:   &protocol.Endpoint{Method: http.MethodPost, Path: "/api/skills/read"},
				},
			},
		},
		Answers: map[string]sigil.Answer{"list": s.skillsList, "file": s.skillsFile, "read": skillsRead},
	}
}

func (s *QNTXServer) skillsList(context.Context, sigil.Sent) (any, *protocol.Refusal) {
	answer := &protocol.Skills{}
	for _, signum := range s.checkedSigna() {
		answer.Skills = append(answer.Skills, skill.OfSignum(signum.Signum))
	}
	return answer, nil
}

func (s *QNTXServer) skillsFile(_ context.Context, sent sigil.Sent) (any, *protocol.Refusal) {
	var names []string
	for _, signum := range s.checkedSigna() {
		names = append(names, signum.GetName())
		if signum.GetName() != sent["name"] {
			continue
		}
		// "we interop": written whether or not Agent Skills would take it, with
		// 「[Opus 5.5] how it departs beside it.」
		held := skill.OfSignum(signum.Signum)
		file, err := skill.File(held)
		if err != nil {
			return nil, &protocol.Refusal{Why: sigil.Failed, Says: err.Error()}
		}
		departs, err := skill.Departs(held)
		if err != nil {
			return nil, &protocol.Refusal{Why: sigil.Failed, Says: err.Error()}
		}
		return &protocol.SkillFile{File: string(file), Departs: departs}, nil
	}
	return nil, &protocol.Refusal{Why: sigil.NotFound, Param: "name",
		Says: governance.Say("no-skill-the-node-holds", "sent", sent["name"], "names", strings.Join(names, ", "))}
}

func skillsRead(_ context.Context, sent sigil.Sent) (any, *protocol.Refusal) {
	read, err := skill.FromFile([]byte(sent["file"]))
	if err != nil {
		return nil, &protocol.Refusal{Why: sigil.Invalid, Param: "file", Says: err.Error()}
	}
	return read, nil
}
