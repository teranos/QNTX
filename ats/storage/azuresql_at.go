package storage

import (
	"strings"

	errors "github.com/teranos/sacred-error"
)

const azureSQLHosts = ".database.windows.net"

// 「[Opus 5.6] AzureSQLAt is the server and the database an azure sql record names, as」
// 「[Opus 5.6] <server>.database.windows.net/<database>. Both go into a connection string,」
// 「[Opus 5.6] so both are held to letters, digits, - and _.」
func AzureSQLAt(named string) (server, database string, err error) {
	host, database, _ := strings.Cut(named, "/")
	name, azures := strings.CutSuffix(host, azureSQLHosts)
	if !azures || !plainName(name) || !plainName(database) {
		return "", "", errors.Newf("%q is not <server>%s/<database>", named, azureSQLHosts)
	}
	return host, database, nil
}

func plainName(name string) bool {
	for _, r := range name {
		if (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && r != '-' && r != '_' {
			return false
		}
	}
	return name != ""
}
