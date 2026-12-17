//go:build !(cgo && rustetcd)

package server

// 「[] backlogKeysOfNode in a build without ats-etcd: none, so the backlog cannot be」
// 「[] turned on. A node whose am.toml names an etcd is refused before it starts」
// 「[] (etcd_named_off.go).」
func (s *QNTXServer) backlogKeysOfNode() backlogKeeper { return nil }
