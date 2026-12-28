//go:build cgo && rustetcd

package server

import (
	"encoding/json"
	"sync"

	"github.com/teranos/QNTX/ats/storage/etcdcgo"
	appcfg "github.com/teranos/QNTX/internal/config"
	"github.com/teranos/QNTX/server/auth"
	errors "github.com/teranos/sacred-error"
)

// "AND LAYE OWNS IDENTITY"
//
// layeSays is laye's record of whose a key is, in the etcd am.toml names: a
// key a person said yes to (/keys/<did>), and a session's key one of those
// admitted (/admitted/<did>). Nil when am.toml names no etcd.
func layeSays() auth.LayeSays {
	cfg, err := appcfg.Load()
	if err != nil || cfg.Etcd.Endpoint == "" {
		return nil
	}
	return layeSaysFrom(
		&etcdPrefix{endpoint: cfg.Etcd.Endpoint, prefix: "/keys/"},
		&etcdPrefix{endpoint: cfg.Etcd.Endpoint, prefix: "/admitted/"},
	)
}

// layeSaysFrom is layeSays read from these two prefixes.
func layeSaysFrom(keys, admitted *etcdPrefix) auth.LayeSays {
	return func(did string) (string, bool, error) {
		if person, found, err := personOf(keys, did); err != nil || found {
			return person, found, err
		}
		raw, found, err := admitted.value(did)
		if err != nil {
			return "", false, err
		}
		if !found {
			return "", false, nil
		}
		var admission struct {
			By string `json:"by"`
		}
		if err := json.Unmarshal(raw, &admission); err != nil || admission.By == "" {
			return "", false, errors.Newf("laye's admission of %s names no key that admitted it", did)
		}
		person, found, err := personOf(keys, admission.By)
		if err == nil && !found {
			err = auth.ErrLetInByNobody
		}
		return person, found, err
	}
}

// "laye owns identity, laye owns login, laye owns A2A"
//
// 「[Fable 5.2] layeUserOf is laye's record of whose User a route is, in the etcd am.toml」
// 「[Fable 5.2] names: /routes/<route> holds the id. Nil when am.toml names no etcd.」
func layeUserOf() auth.LayeUserOf {
	cfg, err := appcfg.Load()
	if err != nil || cfg.Etcd.Endpoint == "" {
		return nil
	}
	routes := &etcdPrefix{endpoint: cfg.Etcd.Endpoint, prefix: "/routes/"}
	users := &etcdPrefix{endpoint: cfg.Etcd.Endpoint, prefix: "/users/"}
	return func(route string) (string, []string, bool, error) {
		id, found, err := routes.value(route)
		if err != nil {
			return "", nil, false, err
		}
		if !found || len(id) == 0 {
			return "", nil, false, nil
		}
		raw, found, err := users.value(string(id))
		if err != nil {
			return "", nil, false, err
		}
		if !found {
			return string(id), []string{route}, true, nil
		}
		var user struct {
			Keys []struct {
				DID string `json:"did"`
			} `json:"keys"`
			Accounts []struct {
				CanonicalID string `json:"canonical_id"`
			} `json:"accounts"`
		}
		if err := json.Unmarshal(raw, &user); err != nil {
			return "", nil, false, errors.Wrapf(err, "laye's User %s does not read", id)
		}
		all := []string{route}
		for _, k := range user.Keys {
			all = append(all, k.DID)
		}
		for _, a := range user.Accounts {
			all = append(all, a.CanonicalID)
		}
		return string(id), all, true, nil
	}
}

// personOf is the person laye's /keys/ record names for did.
func personOf(keys *etcdPrefix, did string) (string, bool, error) {
	raw, found, err := keys.value(did)
	if err != nil || !found {
		return "", false, err
	}
	var yes struct {
		Person string `json:"person"`
	}
	if err := json.Unmarshal(raw, &yes); err != nil || yes.Person == "" {
		return "", false, errors.Newf("laye's record of %s names no person", did)
	}
	return yes.Person, true, nil
}

// etcdPrefix opens etcd when first read, and again after a read it did not answer.
type etcdPrefix struct {
	mu       sync.Mutex
	endpoint string
	prefix   string
	keys     *etcdcgo.Keys
}

func (e *etcdPrefix) held() (map[string][]byte, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.keys == nil {
		keys, err := openEtcdKeys(e.endpoint, e.prefix)
		if err != nil {
			return nil, errors.Wrapf(err, "laye's %s was not read from etcd at %s", e.prefix, e.endpoint)
		}
		e.keys = keys
	}
	held, err := e.keys.Held()
	if err != nil {
		e.keys.Close()
		e.keys = nil
		return nil, errors.Wrapf(err, "laye's %s was not read from etcd at %s", e.prefix, e.endpoint)
	}
	return held, nil
}

// "More PERF please. biggest PERF opportunities"
//
// value is what the one key name holds under the prefix, and whether it is
// held. Every request a session signs asks whose its key is, so that costs the
// keys named: on q, reading the whole of /keys/ and /admitted/ for each one
// took five seconds a request, one request at a time behind this prefix's
// lock (2026-12-14).
func (e *etcdPrefix) value(name string) ([]byte, bool, error) {
	key := e.prefix + name
	read, err := e.read(key)
	if err != nil {
		return nil, false, errors.Wrapf(err, "laye's %s was not read", key)
	}
	kept, found := read[key]
	return kept.Value, found, nil
}
