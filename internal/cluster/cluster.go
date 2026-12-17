// Package cluster holds the key every node of a cluster shares.
//
// "The node should cease to be the primary unit that a human or Agent thinks in."
//
// 「[Fable 5.2] What was derived from a node's key could be read at that node alone. The」
// 「[Fable 5.2] cluster's key is made once, by the node that names the others, and handed to each」
// 「[Fable 5.2] of them sealed for it: etcd carries it and cannot read it.」
package cluster

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/hkdf"
	"crypto/hpke"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/teranos/QNTX/internal/access"
	errors "github.com/teranos/sacred-error"
)

// 「[Fable 5.2] What the cluster keeps in etcd: which key was made, the key sealed for each」
// 「[Fable 5.2] node, what each node asks to have it sealed to, and the keys of what the cluster owns.」
const (
	madeAt    = "/cluster/made"
	sealedFor = "/cluster/key/"
	asksAt    = "/cluster/asks/"
	ownsAt    = "/cluster/owns/"
)

// 「[Fable 5.2] ErrNoKey is a node the cluster's key has not reached.」
var ErrNoKey = errors.New("the cluster's key has not reached this node")

// 「[Fable 5.2] Kept is what one key of the store holds, and the revision it was last put at.」
type Kept struct {
	Value    []byte
	Revision int64
}

// 「[Fable 5.2] Store is where the nodes meet. Swap puts put only while each key in unchanged」
// 「[Fable 5.2] is at the revision named, 0 for one not held.」
type Store interface {
	Read(keys ...string) (map[string]Kept, error)
	Swap(unchanged map[string]int64, put map[string][]byte) (bool, error)
}

// 「[Fable 5.2] Cluster is the cluster as one node of it stands in it.」
type Cluster struct {
	// 「[Fable 5.2] DID and Node are this node's own.」
	DID  string
	Node ed25519.PrivateKey
	// 「[Fable 5.2] Names are the nodes this one names as the cluster's. A node that names any」
	// 「[Fable 5.2] makes the key and seals it for them; it takes it from nobody.」
	Names []string
	// 「[Fable 5.2] From is whether this node takes the key from did. Asked only of a node that」
	// 「[Fable 5.2] names none.」
	From  func(did string) bool
	Store Store
	// 「[Fable 5.2] Dir is where this node keeps its own sealed copies: etcd lost, the key is not.」
	Dir string

	mu  sync.Mutex
	key []byte
}

type made struct {
	ID string `json:"id"`
}

type ask struct {
	Key string `json:"key"`
	Sig string `json:"sig"`
}

type sealed struct {
	ID     string `json:"id"`
	Sealed string `json:"sealed"`
	By     string `json:"by"`
	Sig    string `json:"sig"`
}

type ownKept struct {
	DID    string `json:"did"`
	Sealed string `json:"sealed"`
}

// 「[Fable 5.2] Join is one pass at holding the cluster's key and handing it on: run until it」
// 「[Fable 5.2] answers nil, and after that for the nodes that ask later.」
func (c *Cluster) Join() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.key == nil {
		if err := c.readOwnCopy(); err != nil {
			return err
		}
	}
	read := []string{madeAt, sealedFor + c.DID, asksAt + c.DID}
	for _, did := range c.Names {
		read = append(read, asksAt+did, sealedFor+did)
	}
	held, err := c.Store.Read(read...)
	if err != nil {
		return errors.Wrap(err, "the cluster's key was not read")
	}
	if c.key == nil {
		if err := c.take(held); err != nil {
			return err
		}
	}
	if err := c.stands(held); err != nil {
		return err
	}
	if err := c.ownsStand(); err != nil {
		return err
	}
	return c.handOn(held)
}

// 「[Fable 5.2] ownsStand gives the store back each key this node kept and the store no longer holds.」
func (c *Cluster) ownsStand() error {
	files, err := os.ReadDir(c.Dir)
	if err != nil {
		return errors.Wrapf(err, "what this node keeps of the cluster in %s was not listed", c.Dir)
	}
	here := map[string]string{}
	var read []string
	for _, file := range files {
		if purpose, is := strings.CutPrefix(file.Name(), "of-"); is && !strings.HasSuffix(purpose, ".new") {
			here[ownsAt+purpose] = file.Name()
			read = append(read, ownsAt+purpose)
		}
	}
	if len(read) == 0 {
		return nil
	}
	held, err := c.Store.Read(read...)
	if err != nil {
		return errors.Wrap(err, "the keys of what the cluster owns were not read")
	}
	for at, name := range here {
		if _, is := held[at]; is {
			continue
		}
		value, _, err := c.kept(name)
		if err != nil {
			return err
		}
		if _, err := c.Store.Swap(map[string]int64{at: 0}, map[string][]byte{at: value}); err != nil {
			return errors.Wrapf(err, "the store lost %s and was not given it back", at)
		}
	}
	return nil
}

// 「[Fable 5.2] take gets the key: the one sealed for this node, or a new one where none was」
// 「[Fable 5.2] ever made and this node names the cluster. Otherwise it asks, and has none yet.」
func (c *Cluster) take(held map[string]Kept) error {
	if kept, is := held[sealedFor+c.DID]; is {
		key, err := c.open(kept.Value)
		if err != nil {
			return err
		}
		return c.hold(key, kept.Value)
	}
	if _, was := held[madeAt]; !was && len(c.Names) > 0 {
		key := make([]byte, 32)
		if _, err := rand.Read(key); err != nil {
			return errors.Wrap(err, "the cluster's key was not made")
		}
		put, err := c.putting(key)
		if err != nil {
			return err
		}
		swapped, err := c.Store.Swap(map[string]int64{madeAt: 0, sealedFor + c.DID: 0}, put)
		if err != nil {
			return errors.Wrap(err, "the cluster's key was made and not kept, so it is none")
		}
		if !swapped {
			return errors.New("another node made the cluster's key at the same moment: asked again")
		}
		held[madeAt], held[sealedFor+c.DID] = Kept{Value: put[madeAt], Revision: 1}, Kept{Value: put[sealedFor+c.DID], Revision: 1}
		return c.hold(key, put[sealedFor+c.DID])
	}
	if err := c.asks(held); err != nil {
		return err
	}
	return errors.WithStack(ErrNoKey)
}

// 「[Fable 5.2] stands holds the key this node has against the one the store says was made. A」
// 「[Fable 5.2] store that lost it is given it back; one that says another is refused.」
func (c *Cluster) stands(held map[string]Kept) error {
	kept, is := held[madeAt]
	if !is {
		put, err := c.putting(c.key)
		if err != nil {
			return err
		}
		own := held[sealedFor+c.DID]
		if _, err := c.Store.Swap(map[string]int64{madeAt: 0, sealedFor + c.DID: own.Revision}, put); err != nil {
			return errors.Wrap(err, "the store lost the cluster's key and was not given it back")
		}
		return nil
	}
	var said made
	if err := json.Unmarshal(kept.Value, &said); err != nil {
		return errors.Wrapf(err, "%s did not read", madeAt)
	}
	if said.ID != idOf(c.key) {
		return errors.Newf("this node holds the cluster's key %s, and %s says it is %s", idOf(c.key), madeAt, said.ID)
	}
	return nil
}

// 「[Fable 5.2] handOn seals the key for each node this one names that asked for it.」
func (c *Cluster) handOn(held map[string]Kept) error {
	for _, did := range c.Names {
		asked, is := held[asksAt+did]
		if !is {
			continue
		}
		had := held[sealedFor+did]
		var before sealed
		if had.Revision != 0 && json.Unmarshal(had.Value, &before) == nil && before.ID == idOf(c.key) {
			continue
		}
		to, err := askedKey(did, asked.Value)
		if err != nil {
			return err
		}
		value, err := c.sealTo(did, to, c.key)
		if err != nil {
			return err
		}
		if _, err := c.Store.Swap(map[string]int64{sealedFor + did: had.Revision, asksAt + did: asked.Revision}, map[string][]byte{sealedFor + did: value}); err != nil {
			return errors.Wrapf(err, "the cluster's key was not handed to %s", did)
		}
	}
	return nil
}

// 「[Fable 5.2] asks says, signed as this node, what the key is to be sealed to.」
func (c *Cluster) asks(held map[string]Kept) error {
	box, err := c.box()
	if err != nil {
		return err
	}
	public := base64.StdEncoding.EncodeToString(box.PublicKey().Bytes())
	value, err := json.Marshal(ask{Key: public, Sig: sign(c.Node, "cluster-ask", c.DID, public)})
	if err != nil {
		return errors.Wrap(err, "what this node asks did not marshal")
	}
	had := held[asksAt+c.DID]
	if string(had.Value) == string(value) {
		return nil
	}
	_, err = c.Store.Swap(map[string]int64{asksAt + c.DID: had.Revision}, map[string][]byte{asksAt + c.DID: value})
	return errors.Wrap(err, "this node did not get to ask for the cluster's key")
}

// 「[Fable 5.2] askedKey is what did asked to have the key sealed to, once it is did that asked.」
func askedKey(did string, value []byte) (hpke.PublicKey, error) {
	var said ask
	if err := json.Unmarshal(value, &said); err != nil {
		return nil, errors.Wrapf(err, "what %s asks did not read", did)
	}
	if err := signedBy(did, said.Sig, "cluster-ask", did, said.Key); err != nil {
		return nil, errors.Wrapf(err, "%s did not ask for the cluster's key itself", did)
	}
	raw, err := base64.StdEncoding.DecodeString(said.Key)
	if err != nil {
		return nil, errors.Wrapf(err, "what %s asks to seal to did not read", did)
	}
	public, err := hpke.DHKEM(ecdh.X25519()).NewPublicKey(raw)
	return public, errors.Wrapf(err, "what %s asks to seal to is no key", did)
}

// 「[Fable 5.2] putting is the key as it stands in the store for this node.」
func (c *Cluster) putting(key []byte) (map[string][]byte, error) {
	box, err := c.box()
	if err != nil {
		return nil, err
	}
	own, err := c.sealTo(c.DID, box.PublicKey(), key)
	if err != nil {
		return nil, err
	}
	which, err := json.Marshal(made{ID: idOf(key)})
	if err != nil {
		return nil, errors.Wrap(err, "which key was made did not marshal")
	}
	return map[string][]byte{madeAt: which, sealedFor + c.DID: own}, nil
}

// 「[Fable 5.2] box is what is sealed for this node: derived from its key, so a node rebuilt」
// 「[Fable 5.2] from its record opens what was sealed for it before.」
func (c *Cluster) box() (hpke.PrivateKey, error) {
	from, err := access.DeriveKey(c.Node, "cluster:box")
	if err != nil {
		return nil, err
	}
	box, err := hpke.DHKEM(ecdh.X25519()).DeriveKeyPair(from.Seed())
	return box, errors.Wrap(err, "this node has nothing the cluster's key can be sealed to")
}

func (c *Cluster) sealTo(did string, to hpke.PublicKey, key []byte) ([]byte, error) {
	raw, err := hpke.Seal(to, hpke.HKDFSHA256(), hpke.AES256GCM(), []byte("qntx:cluster-key:"+did), key)
	if err != nil {
		return nil, errors.Wrapf(err, "the cluster's key was not sealed for %s", did)
	}
	said := sealed{ID: idOf(key), Sealed: base64.StdEncoding.EncodeToString(raw), By: c.DID}
	said.Sig = sign(c.Node, "cluster-key", did, said.ID, said.Sealed)
	value, err := json.Marshal(said)
	return value, errors.Wrapf(err, "the cluster's key sealed for %s did not marshal", did)
}

// 「[Fable 5.2] open is the key sealed for this node, by itself or by a node it takes it from.」
func (c *Cluster) open(value []byte) ([]byte, error) {
	var said sealed
	if err := json.Unmarshal(value, &said); err != nil {
		return nil, errors.Wrap(err, "the key sealed for this node did not read")
	}
	if said.By != c.DID && (len(c.Names) > 0 || c.From == nil || !c.From(said.By)) {
		return nil, errors.Newf("%s sealed a key for this node, which takes the cluster's from no such node", said.By)
	}
	if err := signedBy(said.By, said.Sig, "cluster-key", c.DID, said.ID, said.Sealed); err != nil {
		return nil, errors.Wrapf(err, "the key sealed for this node is not %s's", said.By)
	}
	raw, err := base64.StdEncoding.DecodeString(said.Sealed)
	if err != nil {
		return nil, errors.Wrap(err, "the key sealed for this node did not decode")
	}
	box, err := c.box()
	if err != nil {
		return nil, err
	}
	key, err := hpke.Open(box, hpke.HKDFSHA256(), hpke.AES256GCM(), []byte("qntx:cluster-key:"+c.DID), raw)
	if err != nil {
		return nil, errors.Wrap(err, "the key sealed for this node does not open here")
	}
	if len(key) != 32 || idOf(key) != said.ID {
		return nil, errors.Newf("the key sealed for this node is not the %s it is said to be", said.ID)
	}
	return key, nil
}

// 「[Fable 5.2] hold keeps the key, its sealed copy on this node's disk first.」
func (c *Cluster) hold(key, value []byte) error {
	if err := c.keep("key", value); err != nil {
		return err
	}
	c.key = key
	return nil
}

func (c *Cluster) readOwnCopy() error {
	value, is, err := c.kept("key")
	if err != nil || !is {
		return err
	}
	// 「[Fable 5.2] The copy was held to who sealed it when it was taken, and that node may not」
	// 「[Fable 5.2] answer now: what this node kept is not asked about again.」
	own := &Cluster{DID: c.DID, Node: c.Node, From: func(string) bool { return true }}
	key, err := own.open(value)
	if err != nil {
		return errors.Wrapf(err, "this node's own copy of the cluster's key, in %s", c.Dir)
	}
	c.key = key
	return nil
}

// 「[Fable 5.2] aead seals and opens the keys of what the cluster owns; ErrNoKey while the」
// 「[Fable 5.2] cluster's key has not reached this node.」
func (c *Cluster) aead() (cipher.AEAD, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.key == nil {
		if err := c.readOwnCopy(); err != nil {
			return nil, err
		}
	}
	if c.key == nil {
		return nil, errors.WithStack(ErrNoKey)
	}
	under, err := hkdf.Key(sha256.New, c.key, nil, "qntx:cluster:owns", 32)
	if err != nil {
		return nil, errors.Wrap(err, "no key to seal what the cluster owns with")
	}
	block, err := aes.NewCipher(under)
	if err != nil {
		return nil, errors.Wrap(err, "no cipher to seal what the cluster owns with")
	}
	return cipher.NewGCM(block)
}

// 「[Fable 5.2] KeyOf is the key of what purpose names, the same at every node: an agent, or what」
// 「[Fable 5.2] a namespace's secrets are sealed with. own is the key it has here: the first node to」
// 「[Fable 5.2] hold it keeps that as its key, so what was there before the cluster had a key keeps」
// 「[Fable 5.2] its DID, and what was sealed still opens.」
func (c *Cluster) KeyOf(purpose string, own ed25519.PrivateKey) (ed25519.PrivateKey, error) {
	file := "of-" + url.PathEscape(purpose)
	value, here, err := c.kept(file)
	if err != nil {
		return nil, err
	}
	aead, noKey := c.aead()
	if noKey != nil && !errors.Is(noKey, ErrNoKey) {
		return nil, noKey
	}
	if here && noKey == nil {
		return openOwn(aead, purpose, value)
	}
	at := ownsAt + url.PathEscape(purpose)
	held, err := c.Store.Read(at)
	if err != nil {
		return nil, errors.Wrapf(err, "whether the cluster owns %s was not read", purpose)
	}
	kept, is := held[at]
	if noKey != nil {
		if is {
			return nil, errors.Wrapf(noKey, "the cluster owns %s, whose key this node cannot open", purpose)
		}
		return own, nil
	}
	if !is {
		value, err = sealOwn(aead, purpose, own)
		if err != nil {
			return nil, err
		}
		swapped, err := c.Store.Swap(map[string]int64{at: 0}, map[string][]byte{at: value})
		if err != nil {
			return nil, errors.Wrapf(err, "the key of %s was not kept", purpose)
		}
		if !swapped {
			if held, err = c.Store.Read(at); err != nil {
				return nil, errors.Wrapf(err, "the key another node kept for %s was not read", purpose)
			}
			if kept, is = held[at]; !is {
				return nil, errors.Newf("the key of %s was kept by another node, and is gone", purpose)
			}
			value = kept.Value
		}
	} else {
		value = kept.Value
	}
	key, err := openOwn(aead, purpose, value)
	if err != nil {
		return nil, err
	}
	return key, c.keep(file, value)
}

func sealOwn(aead cipher.AEAD, purpose string, key ed25519.PrivateKey) ([]byte, error) {
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, errors.Wrapf(err, "no nonce to seal the key of %s with", purpose)
	}
	public, is := key.Public().(ed25519.PublicKey)
	if !is {
		return nil, errors.Newf("%s has no ed25519 key", purpose)
	}
	value, err := json.Marshal(ownKept{
		DID:    access.EncodeDIDKey(public),
		Sealed: base64.StdEncoding.EncodeToString(aead.Seal(nonce, nonce, key.Seed(), []byte(purpose))),
	})
	return value, errors.Wrapf(err, "the key of %s did not marshal", purpose)
}

func openOwn(aead cipher.AEAD, purpose string, value []byte) (ed25519.PrivateKey, error) {
	var said ownKept
	if err := json.Unmarshal(value, &said); err != nil {
		return nil, errors.Wrapf(err, "the key of %s did not read", purpose)
	}
	raw, err := base64.StdEncoding.DecodeString(said.Sealed)
	if err != nil || len(raw) < aead.NonceSize() {
		return nil, errors.Newf("the key of %s is not sealed as the cluster seals one", purpose)
	}
	seed, err := aead.Open(nil, raw[:aead.NonceSize()], raw[aead.NonceSize():], []byte(purpose))
	if err != nil {
		return nil, errors.Wrapf(err, "the key of %s does not open under the cluster's", purpose)
	}
	if len(seed) != ed25519.SeedSize {
		return nil, errors.Newf("the key of %s is %d bytes", purpose, len(seed))
	}
	return ed25519.NewKeyFromSeed(seed), nil
}

func (c *Cluster) kept(name string) ([]byte, bool, error) {
	value, err := os.ReadFile(filepath.Join(c.Dir, name))
	if os.IsNotExist(err) {
		return nil, false, nil
	}
	return value, err == nil, errors.Wrapf(err, "%s was not read from %s", name, c.Dir)
}

// 「[Fable 5.2] keep writes whole or not at all: half a key is none.」
func (c *Cluster) keep(name string, value []byte) error {
	if err := os.MkdirAll(c.Dir, 0o700); err != nil {
		return errors.Wrapf(err, "could not create %s", c.Dir)
	}
	path := filepath.Join(c.Dir, name)
	if err := os.WriteFile(path+".new", value, 0o600); err != nil {
		return errors.Wrapf(err, "could not write %s", path)
	}
	return errors.Wrapf(os.Rename(path+".new", path), "could not keep %s", path)
}

// 「[Fable 5.2] idOf names a key without saying anything of it.」
func idOf(key []byte) string {
	sum := sha256.Sum256(append([]byte("qntx:cluster-key-id:"), key...))
	return hex.EncodeToString(sum[:8])
}

func said(what []string) []byte { return []byte("qntx:" + strings.Join(what, "\n")) }

func sign(key ed25519.PrivateKey, what ...string) string {
	return base64.StdEncoding.EncodeToString(ed25519.Sign(key, said(what)))
}

func signedBy(did, sig string, what ...string) error {
	public, err := access.DecodeUserDID(did)
	if err != nil {
		return err
	}
	raw, err := base64.StdEncoding.DecodeString(sig)
	if err != nil {
		return errors.Wrap(err, "the signature did not read")
	}
	if !ed25519.Verify(public, said(what), raw) {
		return errors.Newf("the signature is not %s's", did)
	}
	return nil
}
