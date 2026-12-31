package server

import (
	"context"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/teranos/QNTX/internal/governance"
	"github.com/teranos/QNTX/plugin/grpc/protocol"
	"github.com/teranos/QNTX/server/auth"
	"github.com/teranos/QNTX/server/sigil"
	errors "github.com/teranos/sacred-error"
	"google.golang.org/protobuf/proto"
)

// Agent Memory (ADR-055).
//
// "AND QNTX NEEDS TO HOLD IT"
// "NOT THE LAPTOP"
// "I EDIT"
// "ITS IN MEMORY"
//
// The node holds a Memory Store per agent, and a store is a folder of the
// vault: a memory is a note in it. What a person writes in the note is the
// memory, and a note a person deletes is a memory the agent holds no more. No
// harness keeps memory of its own beside it: each reaches its store through
// these sigils.

const memoryPath = "/api/memory"

// The marks an agent's words stand inside (ADR-055): U+300C and U+300D, the
// agent's name in square brackets first.
const (
	agentQuoteOpens  = "「"
	agentQuoteCloses = "」"
)

func (s *QNTXServer) memorySignum() sigil.Signum {
	store := &protocol.Param{Name: "store", Required: true, Says: governance.Say("memory-store")}
	memory := &protocol.Param{Name: "memory", Required: true, Says: governance.Say("memory-memory")}
	return sigil.Signum{
		Signum: &protocol.Signum{
			Name:        "memory",
			Description: governance.Say("memory"),
			Tags:        []string{"memory", "agents", "obsidian"},
			Oasf:        []string{"ai_ml_engineering/agent_development/agent_memory"},
			Sigils: []*protocol.Sigil{
				{
					Name:   "stores",
					Does:   governance.Say("memory-stores"),
					Answer: "protocol.MemoryStores",
					Http:   &protocol.Endpoint{Method: http.MethodGet, Path: memoryPath},
				},
				{
					Name: "keep",
					Does: governance.Say("memory-keep"),
					Takes: []*protocol.Param{
						{Name: "name", Required: true, Says: governance.Say("memory-keep-name")},
						{Name: "place", Required: true, Says: governance.Say("memory-keep-place")},
					},
					Answer: "protocol.MemoryStores",
					Http:   &protocol.Endpoint{Method: http.MethodPost, Path: memoryPath + "/keep"},
				},
				{
					Name:   "list",
					Does:   governance.Say("memory-list"),
					Takes:  []*protocol.Param{store},
					Answer: "protocol.Memories",
					Http:   &protocol.Endpoint{Method: http.MethodGet, Path: memoryPath + "/{store}"},
				},
				{
					Name:   "read",
					Does:   governance.Say("memory-read"),
					Takes:  []*protocol.Param{store, memory},
					Answer: "protocol.Memory",
					Http:   &protocol.Endpoint{Method: http.MethodGet, Path: memoryPath + "/{store}/{memory}"},
				},
				{
					Name: "write",
					Does: governance.Say("memory-write"),
					Takes: []*protocol.Param{store, memory,
						{Name: "text", Required: true, Says: governance.Say("memory-write-text")},
					},
					Answer: "protocol.Memory",
					Http:   &protocol.Endpoint{Method: http.MethodPost, Path: memoryPath + "/{store}/{memory}"},
				},
				{
					Name:   "forget",
					Does:   governance.Say("memory-forget"),
					Takes:  []*protocol.Param{store, memory},
					Answer: "protocol.Memories",
					Http:   &protocol.Endpoint{Method: http.MethodPost, Path: memoryPath + "/{store}/{memory}/forget"},
				},
				{
					Name: "merge",
					Does: governance.Say("memory-merge"),
					Takes: []*protocol.Param{store,
						{Name: "from", Required: true, Says: governance.Say("memory-merge-from")},
					},
					Answer: "protocol.Memories",
					Http:   &protocol.Endpoint{Method: http.MethodPost, Path: memoryPath + "/{store}/merge"},
				},
			},
		},
		Answers: map[string]sigil.Answer{
			"stores": s.whereMemoryIs(s.memoryStores, memoryAsk{answer: func() proto.Message { return &protocol.MemoryStores{} }}),
			"keep":   s.memoryKeep,
			"list":   s.whereMemoryIs(s.memoryList, memoryAsk{takes: []string{"store"}, answer: memoriesAnswered}),
			"read":   s.whereMemoryIs(s.memoryRead, memoryAsk{takes: []string{"store", "memory"}, answer: memoryAnswered}),
			"write":  s.whereMemoryIs(s.memoryWrite, memoryAsk{takes: []string{"store", "memory"}, posts: true, answer: memoryAnswered}),
			"forget": s.whereMemoryIs(s.memoryForget, memoryAsk{takes: []string{"store", "memory"}, posts: true, then: "/forget", answer: memoriesAnswered}),
			"merge":  s.whereMemoryIs(s.memoryMerge, memoryAsk{takes: []string{"store"}, posts: true, then: "/merge", answer: memoriesAnswered}),
		},
	}
}

// memoryKept is the vault that backs memory and the folder on the box the
// stores are under.
func (s *QNTXServer) memoryKept() (memoryVault, string, *protocol.Refusal) {
	vault, err := s.nodeRecords().MemoryVault()
	if err != nil {
		return memoryVault{}, "", &protocol.Refusal{Why: sigil.Failed, Says: err.Error()}
	}
	if vault.Memory == "" {
		var refused *protocol.Refusal
		if vault, refused = s.memoryOfItsVault(); refused != nil {
			return memoryVault{}, "", refused
		}
	}
	return vault, filepath.Join(vault.Path, filepath.FromSlash(vault.Memory)), nil
}

// 「[Opus 5.6] memoryPlace is where in its vault a node keeps memory that nobody said a」
// 「[Opus 5.6] place for.」
const memoryPlace = "Memory"

// 「[Opus 5.6] memoryOfItsVault is memory where nobody said memory keep: in the vault this」
// 「[Opus 5.6] node keeps, whose copy is on the box, at the place the vault says or else at」
// 「[Opus 5.6] memoryPlace. Of several vaults that say none, no one is picked.」
func (s *QNTXServer) memoryOfItsVault() (memoryVault, *protocol.Refusal) {
	none := &protocol.Refusal{Why: sigil.NotFound, Says: governance.Say("no-vault-backs-memory-on-this-node")}
	vaults, refused := s.vaultsHere()
	if refused != nil {
		// 「[Opus 5.6] What is not known here is not that there is none.」
		return memoryVault{}, &protocol.Refusal{Why: sigil.Failed, Says: refused.GetSays()}
	}
	var here []memoryVault
	var names []string
	for _, vault := range vaults {
		if vault.GetMemory() != "" {
			return memoryVault{Name: vault.GetName(), Path: vault.GetPath(), Memory: vault.GetMemory()}, nil
		}
		here = append(here, memoryVault{Name: vault.GetName(), Path: vault.GetPath(), Memory: memoryPlace})
		names = append(names, vault.GetName())
	}
	switch len(here) {
	case 0:
		return memoryVault{}, none
	case 1:
		return here[0], nil
	}
	return memoryVault{}, &protocol.Refusal{Why: sigil.NotFound, Says: governance.Say("memory-is-kept-in-one-of-its-vaults", "vaults", strings.Join(names, " and "))}
}

// 「[Opus 5.6] vaultsHere is each vault this node keeps whose copy is on the box.」
func (s *QNTXServer) vaultsHere() ([]*protocol.Vault, *protocol.Refusal) {
	list, linked := s.linkedAnswer(vaultSignumName, "list")
	if !linked {
		return nil, nil
	}
	vaults, refused := vaultsOf(s.ctx, list)
	if refused != nil {
		return nil, refused
	}
	return slices.DeleteFunc(slices.Clone(vaults), func(vault *protocol.Vault) bool { return vault.GetSetup() != "" }), nil
}

// 「[Opus 5.6] vaultsOf is what a vault signum's list answers.」
func vaultsOf(ctx context.Context, list sigil.Answer) ([]*protocol.Vault, *protocol.Refusal) {
	got, refused := list(ctx, sigil.Sent{})
	if refused != nil {
		return nil, refused
	}
	vaults, ok := got.(*protocol.Vaults)
	if !ok {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: governance.Say("vault-list-answered-something-that-is-no")}
	}
	return vaults.GetVaults(), nil
}

// aNoteName is whether name is one note's or one folder's own name: no path,
// and nothing of Obsidian's own, which starts with a dot.
func aNoteName(name string) bool {
	return name != "" && name == strings.TrimSpace(name) && !strings.HasPrefix(name, ".") &&
		!strings.ContainsAny(name, `/\`) && filepath.IsLocal(name)
}

// storeAt is the folder of the store sent names, under where memory is kept.
func (s *QNTXServer) storeAt(sent sigil.Sent, param string) (string, string, *protocol.Refusal) {
	name := sent[param]
	if !aNoteName(name) {
		return "", "", &protocol.Refusal{Why: sigil.Invalid, Param: param, Says: governance.Say("a-memory-store-is-named-as-one", "name", name)}
	}
	_, kept, refused := s.memoryKept()
	if refused != nil {
		return "", "", refused
	}
	return name, filepath.Join(kept, name), nil
}

// memoryAt is the note of the memory sent names, in its store.
func (s *QNTXServer) memoryAt(sent sigil.Sent) (store, name, note string, refused *protocol.Refusal) {
	store, at, refused := s.storeAt(sent, "store")
	if refused != nil {
		return "", "", "", refused
	}
	name = sent["memory"]
	if !aNoteName(name) {
		return "", "", "", &protocol.Refusal{Why: sigil.Invalid, Param: "memory", Says: governance.Say("a-memory-is-named-as-one-note", "name", name)}
	}
	return store, name, filepath.Join(at, name+".md"), nil
}

// memoriesIn is every memory of the store at folder, by name, without its text.
func memoriesIn(store, folder string) ([]*protocol.Memory, error) {
	entries, err := os.ReadDir(folder)
	if errors.Is(err, fs.ErrNotExist) {
		return []*protocol.Memory{}, nil
	}
	if err != nil {
		return nil, errors.Wrapf(err, "the Memory Store %s at %s was not read", store, folder)
	}
	memories := []*protocol.Memory{}
	for _, entry := range entries {
		name, isNote := strings.CutSuffix(entry.Name(), ".md")
		if entry.IsDir() || !isNote || !aNoteName(name) {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			return nil, errors.Wrapf(err, "the memory %s of %s was not read", name, store)
		}
		memories = append(memories, &protocol.Memory{Store: store, Name: name, Modified: info.ModTime().UTC().Format(time.RFC3339)})
	}
	slices.SortFunc(memories, func(a, b *protocol.Memory) int { return strings.Compare(a.GetName(), b.GetName()) })
	return memories, nil
}

func (s *QNTXServer) memoryStores(context.Context, sigil.Sent) (any, *protocol.Refusal) {
	vault, kept, refused := s.memoryKept()
	if refused != nil {
		return nil, refused
	}
	answer := &protocol.MemoryStores{Vault: vault.Name, Place: vault.Memory, Stores: []*protocol.MemoryStore{}}
	entries, err := os.ReadDir(kept)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: governance.Say("where-memory-is-kept-was-not-read", "kept", kept, "error", err.Error())}
	}
	for _, entry := range entries {
		if !entry.IsDir() || !aNoteName(entry.Name()) {
			continue
		}
		memories, err := memoriesIn(entry.Name(), filepath.Join(kept, entry.Name()))
		if err != nil {
			return nil, &protocol.Refusal{Why: sigil.Failed, Says: err.Error()}
		}
		answer.Stores = append(answer.Stores, &protocol.MemoryStore{
			Name: entry.Name(), Memories: int32(len(memories)), Place: vault.Memory + "/" + entry.Name(),
		})
	}
	return answer, nil
}

func (s *QNTXServer) memoryKeep(ctx context.Context, sent sigil.Sent) (any, *protocol.Refusal) {
	place := strings.TrimSpace(sent["place"])
	if place == "" || filepath.IsAbs(place) || !filepath.IsLocal(place) {
		return nil, &protocol.Refusal{Why: sigil.Invalid, Param: "place", Says: governance.Say("where-memory-is-kept-is-a-place", "place", place)}
	}
	place = filepath.ToSlash(filepath.Clean(place))
	name := strings.TrimSpace(sent["name"])
	path, refused := s.vaultPathOf(ctx, name)
	if refused.GetWhy() == sigil.NotFound {
		return s.memoryKeptAtAPeer(ctx, name, place, refused)
	}
	if refused != nil {
		return nil, refused
	}
	// One vault backs memory: a store is in one place, and the newest line holds.
	if err := s.nodeRecords().SetMemoryVault(actorOf(ctx), memoryVault{Name: name, Path: path, Memory: place}); err != nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: err.Error()}
	}
	return s.memoryStores(ctx, sent)
}

// vaultPathOf is where the vault named keeps its copy on the box, as the vault
// signum says: the vault is a linked subsystem's (Provenance), not the node's.
func (s *QNTXServer) vaultPathOf(ctx context.Context, name string) (string, *protocol.Refusal) {
	for _, served := range s.checkedSigna() {
		if served.GetName() != "vault" {
			continue
		}
		list, answers := served.Answers["list"]
		if !answers {
			break
		}
		vaults, refused := vaultsOf(ctx, list)
		if refused != nil {
			return "", refused
		}
		for _, vault := range vaults {
			if vault.GetName() == name {
				return vault.GetPath(), nil
			}
		}
		return "", &protocol.Refusal{Why: sigil.NotFound, Param: "name", Says: governance.Say("the-node-keeps-no-vault-named", "name", name)}
	}
	return "", &protocol.Refusal{Why: sigil.NotFound, Param: "name", Says: governance.Say("this-node-serves-no-vault-list-so")}
}

func (s *QNTXServer) memoryList(_ context.Context, sent sigil.Sent) (any, *protocol.Refusal) {
	store, at, refused := s.storeAt(sent, "store")
	if refused != nil {
		return nil, refused
	}
	memories, err := memoriesIn(store, at)
	if err != nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: err.Error()}
	}
	return &protocol.Memories{Store: store, Memories: memories}, nil
}

func (s *QNTXServer) memoryRead(_ context.Context, sent sigil.Sent) (any, *protocol.Refusal) {
	store, name, note, refused := s.memoryAt(sent)
	if refused != nil {
		return nil, refused
	}
	return readMemory(store, name, note)
}

// readMemory is the memory name of store, as its note reads now.
func readMemory(store, name, note string) (*protocol.Memory, *protocol.Refusal) {
	text, err := os.ReadFile(note)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, &protocol.Refusal{Why: sigil.NotFound, Param: "memory", Says: governance.Say("holds-no-memory-named", "store", store, "name", name)}
	}
	if err != nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: governance.Say("the-memory-of-was-not-read", "name", name, "store", store, "error", err.Error())}
	}
	info, err := os.Stat(note)
	if err != nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: governance.Say("the-memory-of-was-not-read", "name", name, "store", store, "error", err.Error())}
	}
	return &protocol.Memory{Store: store, Name: name, Text: string(text), Modified: info.ModTime().UTC().Format(time.RFC3339)}, nil
}

// inItsOwnQuotation is what an agent wrote, standing inside 「 」 with its name
// first. What already stands so, by any agent, is as it was written.
func inItsOwnQuotation(called, text string) string {
	text = strings.TrimSpace(text)
	if strings.HasPrefix(text, agentQuoteOpens+"[") && strings.HasSuffix(text, agentQuoteCloses) {
		return text + "\n"
	}
	return agentQuoteOpens + "[" + called + "] " + text + agentQuoteCloses + "\n"
}

// writtenBy is the name of the agent asking, and whether an agent asks: a
// person's words are theirs, and stand as they wrote them.
func (s *QNTXServer) writtenBy(ctx context.Context) (string, bool, *protocol.Refusal) {
	admitted, gated := auth.AdmissionFrom(ctx)
	if !gated {
		return "", false, &protocol.Refusal{Why: sigil.NotAllowed, Says: governance.Say("a-memory-is-written-by-whoever-the")}
	}
	did, refusal := itsOwnDID(admitted)
	if refusal != nil {
		return "", false, nil
	}
	names, err := s.agentNames()
	if err != nil {
		return "", false, &protocol.Refusal{Why: sigil.Failed, Says: governance.Say("the-name-of-the-agent-writing-was", "error", err.Error())}
	}
	if at := slices.IndexFunc(names, func(kept agentName) bool { return kept.did == did && !kept.let }); at >= 0 {
		return names[at].name, true, nil
	}
	return did, true, nil
}

// 「[Opus 5.6] asItsWriterSaysIt is text as the memory holds it: an agent's in its own」
// 「[Opus 5.6] quotation, a person's as they wrote it.」
func (s *QNTXServer) asItsWriterSaysIt(ctx context.Context, text string) (string, *protocol.Refusal) {
	if strings.TrimSpace(text) == "" {
		return "", &protocol.Refusal{Why: sigil.Invalid, Param: "text", Says: governance.Say("a-memory-says-something-and-this-said")}
	}
	called, anAgent, refused := s.writtenBy(ctx)
	if refused != nil {
		return "", refused
	}
	if anAgent {
		text = inItsOwnQuotation(called, text)
	}
	return text, nil
}

func (s *QNTXServer) memoryWrite(ctx context.Context, sent sigil.Sent) (any, *protocol.Refusal) {
	store, name, note, refused := s.memoryAt(sent)
	if refused != nil {
		return nil, refused
	}
	text, refused := s.asItsWriterSaysIt(ctx, sent["text"])
	if refused != nil {
		return nil, refused
	}
	if err := os.MkdirAll(filepath.Dir(note), 0o755); err != nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: governance.Say("the-memory-store-was-not-made", "store", store, "error", err.Error())}
	}
	if err := os.WriteFile(note, []byte(text), 0o644); err != nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: governance.Say("the-memory-of-was-not-written", "name", name, "store", store, "error", err.Error())}
	}
	return readMemory(store, name, note)
}

func (s *QNTXServer) memoryForget(ctx context.Context, sent sigil.Sent) (any, *protocol.Refusal) {
	store, name, note, refused := s.memoryAt(sent)
	if refused != nil {
		return nil, refused
	}
	err := os.Remove(note)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, &protocol.Refusal{Why: sigil.NotFound, Param: "memory", Says: governance.Say("holds-no-memory-named", "store", store, "name", name)}
	}
	if err != nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: governance.Say("the-memory-of-was-not-forgotten", "name", name, "store", store, "error", err.Error())}
	}
	return s.memoryList(ctx, sent)
}

func (s *QNTXServer) memoryMerge(ctx context.Context, sent sigil.Sent) (any, *protocol.Refusal) {
	store, into, refused := s.storeAt(sent, "store")
	if refused != nil {
		return nil, refused
	}
	other, from, refused := s.storeAt(sent, "from")
	if refused != nil {
		return nil, refused
	}
	if other == store {
		return nil, &protocol.Refusal{Why: sigil.Invalid, Param: "from", Says: governance.Say("is-merged-into-another-store-not-into", "store", store)}
	}
	coming, err := memoriesIn(other, from)
	if err != nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: err.Error()}
	}
	if len(coming) == 0 {
		return nil, &protocol.Refusal{Why: sigil.NotFound, Param: "from", Says: governance.Say("holds-no-memory-to-merge", "other", other)}
	}
	held, err := memoriesIn(store, into)
	if err != nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: err.Error()}
	}
	both := []string{}
	for _, memory := range coming {
		if slices.ContainsFunc(held, func(kept *protocol.Memory) bool { return kept.GetName() == memory.GetName() }) {
			both = append(both, memory.GetName())
		}
	}
	if len(both) > 0 {
		return nil, &protocol.Refusal{Why: sigil.Invalid, Param: "from",
			Says: governance.Say("and-both-hold-nothing-was-merged", "store", store, "other", other, "both", strings.Join(both, ", "))}
	}
	if err := os.MkdirAll(into, 0o755); err != nil {
		return nil, &protocol.Refusal{Why: sigil.Failed, Says: governance.Say("the-memory-store-was-not-made", "store", store, "error", err.Error())}
	}
	for _, memory := range coming {
		note := memory.GetName() + ".md"
		if err := os.Rename(filepath.Join(from, note), filepath.Join(into, note)); err != nil {
			return nil, &protocol.Refusal{Why: sigil.Failed, Says: governance.Say("the-memory-of-was-not-merged-into", "memory", memory.GetName(), "other", other, "store", store, "error", err.Error())}
		}
	}
	// The store merged in is gone when nothing else was in its folder.
	if err := os.Remove(from); err != nil && !errors.Is(err, fs.ErrNotExist) {
		s.logger.Infow("A Memory Store merged into another keeps its folder: it holds more than memories", "store", other, "folder", from, "because", err.Error())
	}
	return s.memoryList(ctx, sent)
}
