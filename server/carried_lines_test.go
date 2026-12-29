package server

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ipfs/go-cid"
	did "github.com/ucan-wg/go-did-it"
	"github.com/ucan-wg/go-did-it/crypto/ed25519"
	didkey "github.com/ucan-wg/go-did-it/verifiers/did-key"
	"github.com/ucan-wg/go-ucan/pkg/command"
	"github.com/ucan-wg/go-ucan/pkg/policy"
	"github.com/ucan-wg/go-ucan/token/delegation"
	"github.com/ucan-wg/go-ucan/token/invocation"

	"github.com/teranos/QNTX/ats"
	"github.com/teranos/QNTX/ats/signing"
	"github.com/teranos/QNTX/ats/types"
	"github.com/teranos/QNTX/ats/ucan"
	"github.com/teranos/QNTX/server/auth"
)

// 「[Opus 5.6] broughtTo posts a UCAN to s as caller, and reads what it answered.」
func broughtTo(t *testing.T, s *QNTXServer, caller *auth.Admission, sealed []byte) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	rec := postAs(s, caller, `{"ucan":"`+base64.StdEncoding.EncodeToString(sealed)+`"}`)
	var said map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &said); err != nil {
		t.Fatalf("%v: %s", err, rec.Body.String())
	}
	return rec, said
}

func agreed(t *testing.T, name string) []byte {
	t.Helper()
	sealed, err := os.ReadFile("../ats/ucan/testdata/" + name + ".cbor")
	if err != nil {
		t.Fatal(err)
	}
	return sealed
}

// 「[Opus 5.6] aPair is two keys and what the first gives the second of itself.」
type aPair struct {
	key      ed25519.PrivateKey
	from, to did.DID
}

func newPair(t *testing.T) aPair {
	t.Helper()
	_, key, err := ed25519.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	_, other, err := ed25519.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	return aPair{key: key, from: didkey.FromPrivateKey(key), to: didkey.FromPrivateKey(other)}
}

func (p aPair) gives(t *testing.T, what string) []byte {
	t.Helper()
	said, err := delegation.Root(p.from, p.to, command.MustParse("/"+what), policy.Policy{})
	if err != nil {
		t.Fatal(err)
	}
	sealed, _, err := said.ToSealed(p.key)
	if err != nil {
		t.Fatal(err)
	}
	return sealed
}

func (p aPair) takesBack(t *testing.T, id string) []byte {
	t.Helper()
	named, err := cid.Decode(id)
	if err != nil {
		t.Fatal(err)
	}
	said, err := invocation.New(p.from, command.MustParse("/ucan/revoke"), p.from, nil, invocation.WithArgument("revoke", named))
	if err != nil {
		t.Fatal(err)
	}
	sealed, _, err := said.ToSealed(p.key)
	if err != nil {
		t.Fatal(err)
	}
	return sealed
}

func everyLine(t *testing.T, store ats.AttestationStore) []*types.As {
	t.Helper()
	found, err := store.GetAttestations(ats.AttestationFilter{TimeStart: types.Unbounded(), TimeEnd: types.Unbounded(), Limit: ats.EveryRow})
	if err != nil {
		t.Fatal(err)
	}
	return found
}

// "i would say so yes"
//
// 「[Opus 5.6] ROBERT, BOB and ALICE never logged in here. Tim brings what they signed, the second line before the」
// 「[Opus 5.6] first: it is kept, by who signed it, and holds once the first is there.」
func TestALineIsTakenFromWhoeverBringsIt(t *testing.T) {
	s, store := writingServer(t)

	rec, said := broughtTo(t, s, personSession(), agreed(t, "2-alice-by-bob"))
	if rec.Code != http.StatusCreated || said["holds"] != false || said["why"] == nil {
		t.Fatalf("the second line alone: %d %v", rec.Code, said)
	}
	rec, said = broughtTo(t, s, personSession(), agreed(t, "1-bob-by-robert"))
	if rec.Code != http.StatusCreated || said["holds"] != true {
		t.Fatalf("the first line: %d %v", rec.Code, said)
	}
	rec, said = broughtTo(t, s, personSession(), agreed(t, "2-alice-by-bob"))
	if rec.Code != http.StatusOK || said["status"] != "exists" || said["holds"] != true {
		t.Fatalf("the second line again: %d %v", rec.Code, said)
	}

	kept := everyLine(t, store)
	if len(kept) != 2 {
		t.Fatalf("%d lines are kept, want 2", len(kept))
	}
	for _, as := range kept {
		if len(as.Actors) != 1 || as.Actors[0] == timsAccount || !strings.HasPrefix(as.Actors[0], "did:key:") {
			t.Errorf("%s is by %v, and not by the key that signed it", as.ID, as.Actors)
		}
		if as.Attributes["brought_by"] != timsAccount {
			t.Errorf("%s was brought by %v", as.ID, as.Attributes["brought_by"])
		}
		if err := signing.Verify(as); err != nil {
			t.Errorf("%s: %v", as.ID, err)
		}
	}
}

func TestWhatIsTakenBackHoldsNoMore(t *testing.T) {
	s, _ := writingServer(t)
	noah := newPair(t)
	given := noah.gives(t, "read")
	_, said := broughtTo(t, s, personSession(), given)
	if said["holds"] != true {
		t.Fatalf("%v", said)
	}
	// 「[Opus 5.6] Tim's token may write noted and nothing else. Taking back needs no word.」
	if rec, back := broughtTo(t, s, personSession(), newPair(t).takesBack(t, said["id"].(string))); back["holds"] != false {
		t.Fatalf("a stranger took it back: %d %v", rec.Code, back)
	}
	if rec, back := broughtTo(t, s, tokenAdmission(), noah.takesBack(t, said["id"].(string))); rec.Code != http.StatusCreated || back["holds"] != true {
		t.Fatalf("%d %v", rec.Code, back)
	}
	if rec, again := broughtTo(t, s, personSession(), given); again["holds"] != false {
		t.Fatalf("brought again after it was taken back: %d %v", rec.Code, again)
	}
}

func TestACarriedLineIsRefused(t *testing.T) {
	noah := newPair(t)
	read := base64.StdEncoding.EncodeToString(noah.gives(t, "read"))
	for name, asked := range map[string]struct {
		caller *auth.Admission
		body   string
		code   int
	}{
		"brought by nobody":             {nil, `{"ucan":"` + read + `"}`, http.StatusForbidden},
		"by one who may not write read": {tokenAdmission(), `{"ucan":"` + read + `"}`, http.StatusForbidden},
		"with words of its own":         {personSession(), `{"ucan":"` + read + `","actors":["ROOT"]}`, http.StatusBadRequest},
		"that is no UCAN":               {personSession(), `{"ucan":"bm90IG9uZQ=="}`, http.StatusBadRequest},
		"that grants a role":            {personSession(), `{"ucan":"` + base64.StdEncoding.EncodeToString(noah.gives(t, "role:granted")) + `"}`, http.StatusForbidden},
		"that revokes a role":           {personSession(), `{"ucan":"` + base64.StdEncoding.EncodeToString(noah.gives(t, "role:revoked")) + `"}`, http.StatusForbidden},
		"that takes a door from a role": {personSession(), `{"ucan":"` + base64.StdEncoding.EncodeToString(noah.gives(t, "reach:revoked")) + `"}`, http.StatusForbidden},
		"that takes a word from a role": {personSession(), `{"ucan":"` + base64.StdEncoding.EncodeToString(noah.gives(t, "words:revoked")) + `"}`, http.StatusForbidden},
	} {
		t.Run(name, func(t *testing.T) {
			s, store := writingServer(t)
			if rec := postAs(s, asked.caller, asked.body); rec.Code != asked.code {
				t.Fatalf("status = %d, want %d: %s", rec.Code, asked.code, rec.Body.String())
			}
			if kept := everyLine(t, store); len(kept) != 0 {
				t.Fatalf("%d lines were kept", len(kept))
			}
		})
	}
}

// 「[Opus 5.6] Tim's token may write noted and nothing else, so it brings no line that says read: not as its own」
// 「[Opus 5.6] line, and not under a word it may write.」
func TestAUCANUnderAnotherWordCountsForNothing(t *testing.T) {
	s, store := writingServer(t)
	first, err := ucan.Read(agreed(t, "1-bob-by-robert"))
	if err != nil {
		t.Fatal(err)
	}
	as := first.As(timsAccount, time.Now())
	as.ID, as.Predicates = "AS-NOTED", []string{"noted"}
	body, err := json.Marshal(map[string]any{"id": as.ID, "subjects": as.Subjects, "predicates": as.Predicates,
		"contexts": as.Contexts, "source": as.Source, "attributes": as.Attributes})
	if err != nil {
		t.Fatal(err)
	}
	if rec := postAs(s, tokenAdmission(), string(body)); rec.Code != http.StatusBadRequest {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
	// 「[Opus 5.6] A plugin writes to the store itself, and not by that door.」
	if err := store.CreateAttestation(as); err != nil {
		t.Fatal(err)
	}
	if rec, said := broughtTo(t, s, personSession(), agreed(t, "2-alice-by-bob")); rec.Code != http.StatusCreated || said["holds"] != false {
		t.Fatalf("%d %v", rec.Code, said)
	}
}

// 「[Opus 5.6] A writer names the id of an ordinary line. One standing where a line that takes back belongs is said,」
// 「[Opus 5.6] and not answered as that line being kept.」
func TestAnIDTakenByAnotherLineIsSaid(t *testing.T) {
	s, _ := writingServer(t)
	noah := newPair(t)
	_, said := broughtTo(t, s, personSession(), noah.gives(t, "read"))
	back := noah.takesBack(t, said["id"].(string))
	hash, err := cid.V1Builder{Codec: cid.DagCBOR, MhType: 0x12}.Sum(back)
	if err != nil {
		t.Fatal(err)
	}
	if rec := postAs(s, personSession(), `{"id":"`+hash.String()+`","subjects":["qntx"],"predicates":["noted"],"contexts":["_"]}`); rec.Code != http.StatusCreated {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
	if rec, answer := broughtTo(t, s, personSession(), back); rec.Code != http.StatusConflict {
		t.Fatalf("%d %v", rec.Code, answer)
	}
}

// 「[Opus 5.6] In a batch each is answered once all of it is written, so the order they are in is not asked.」
func TestAChainIsBroughtInOneBatch(t *testing.T) {
	s, _ := writingServer(t)
	var batch []map[string]string
	for _, name := range []string{"3-allister-by-alice", "2-alice-by-bob", "1-bob-by-robert"} {
		batch = append(batch, map[string]string{"ucan": base64.StdEncoding.EncodeToString(agreed(t, name))})
	}
	body, err := json.Marshal(batch)
	if err != nil {
		t.Fatal(err)
	}
	var said struct {
		Results []struct {
			Status int            `json:"status"`
			Answer map[string]any `json:"answer"`
		} `json:"results"`
	}
	rec := postAs(s, personSession(), string(body))
	if err := json.Unmarshal(rec.Body.Bytes(), &said); err != nil {
		t.Fatalf("%v: %s", err, rec.Body.String())
	}
	if len(said.Results) != 3 {
		t.Fatalf("%s", rec.Body.String())
	}
	for i, one := range said.Results {
		if one.Status != http.StatusCreated || one.Answer["holds"] != true {
			t.Errorf("%d of the batch: %v", i, one)
		}
	}
	for _, name := range []string{"3-allister-by-alice", "2-alice-by-bob"} {
		if _, again := broughtTo(t, s, personSession(), agreed(t, name)); again["holds"] != true {
			t.Errorf("%s: %v", name, again)
		}
	}
}
