package auth

import (
	"context"
	"crypto/rsa"
	"encoding/base64"
	"math/big"
	"net/http"

	errors "github.com/teranos/sacred-error"
)

// 「[Opus 5.6] publishedKey is the public key a provider publishes under one kid. Fetched」
// 「[Opus 5.6] at every exchange: a login is rare, and a provider rotates keys on its own」
// 「[Opus 5.6] schedule.」
func publishedKey(ctx context.Context, whose, keysURL, kid string) (*rsa.PublicKey, error) {
	if kid == "" {
		return nil, errors.New("the identity token names no key id")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, keysURL, nil)
	if err != nil {
		return nil, errors.Wrapf(err, "failed to build the keys request against %s", keysURL)
	}
	var published struct {
		Keys []struct {
			Kty string `json:"kty"`
			Kid string `json:"kid"`
			N   string `json:"n"`
			E   string `json:"e"`
		} `json:"keys"`
	}
	if err := getJSON(req, whose+"'s keys", &published); err != nil {
		return nil, err
	}
	for _, key := range published.Keys {
		if key.Kid != kid {
			continue
		}
		if key.Kty != "RSA" {
			return nil, errors.Newf("%s's key %s is %s, not RSA", whose, kid, key.Kty)
		}
		n, err := base64.RawURLEncoding.DecodeString(key.N)
		if err != nil {
			return nil, errors.Wrapf(err, "%s's key %s has an unreadable modulus", whose, kid)
		}
		e, err := base64.RawURLEncoding.DecodeString(key.E)
		if err != nil {
			return nil, errors.Wrapf(err, "%s's key %s has an unreadable exponent", whose, kid)
		}
		return &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(new(big.Int).SetBytes(e).Int64())}, nil
	}
	return nil, errors.Newf("%s publishes no key %s", keysURL, kid)
}
