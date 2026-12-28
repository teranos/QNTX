package config

import (
	"os"

	errors "github.com/teranos/sacred-error"
)

// 「[Opus 5.6] Machine is the name every number this node sends Sentry carries (sentry.server.address):」
// 「[Opus 5.6] server_name, or the hostname where it is empty, as the Sentry SDK has it.」
func (c SentryConfig) Machine() (string, error) {
	if c.ServerName != "" {
		return c.ServerName, nil
	}
	hostname, err := os.Hostname()
	if err != nil {
		return "", errors.Wrap(err, "sentry.server_name is empty and the hostname could not be read, so this machine's numbers cannot be told from another's")
	}
	return hostname, nil
}
