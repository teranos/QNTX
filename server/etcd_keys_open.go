//go:build cgo && rustetcd

package server

import (
	"os"
	"strings"

	"github.com/teranos/QNTX/ats/storage/etcdcgo"
	appcfg "github.com/teranos/QNTX/internal/config"
	errors "github.com/teranos/sacred-error"
)

// "names and collections and just smaller things, messages say's status"
//
// openEtcdKeys opens the keys under prefix as the user am.toml's [etcd] names,
// with the password its password_file holds; as nobody when it names none.
func openEtcdKeys(endpoint, prefix string) (*etcdcgo.Keys, error) {
	user, password, err := etcdUser()
	if err != nil {
		return nil, err
	}
	return etcdcgo.OpenKeysAs(endpoint, prefix, user, password)
}

// 「[Opus 5.6] watchEtcdKey watches one whole key as that same user.」
func watchEtcdKey(endpoint, key string) (*etcdcgo.Watch, error) {
	user, password, err := etcdUser()
	if err != nil {
		return nil, err
	}
	return etcdcgo.WatchAs(endpoint, key, user, password)
}

// 「[Opus 5.6] etcdUser is the user am.toml's [etcd] names, and its password; empty when it names none.」
func etcdUser() (user, password string, err error) {
	cfg, err := appcfg.Load()
	if err != nil {
		return "", "", errors.Wrap(err, "am.toml was not read for the etcd user")
	}
	user = cfg.Etcd.User
	if user == "" {
		return "", "", nil
	}
	if cfg.Etcd.PasswordFile == "" {
		return "", "", errors.Newf("am.toml's [etcd] names the user %q and no password_file", user)
	}
	held, err := os.ReadFile(cfg.Etcd.PasswordFile)
	if err != nil {
		return "", "", errors.Wrapf(err, "the password of the etcd user %q was not read", user)
	}
	return user, strings.TrimSpace(string(held)), nil
}
