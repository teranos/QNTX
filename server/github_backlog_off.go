//go:build !(cgo && rustetcd)

package server

// 「[Fable 5.2] backlogKeysOfNode in a build without ats-etcd: none, so the backlog cannot be」
// 「[Fable 5.2] turned on. A node whose am.toml names an etcd is refused before it starts」
// 「[Fable 5.2] (etcd_named_off.go).」
func (s *QNTXServer) backlogKeysOfNode() backlogKeeper { return nil }
