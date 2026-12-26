//go:build !(cgo && rustetcd)

package server

// 「[Opus 5.6] machinesAtEtcd in a build without ats-etcd: no machine is read, and none is given a limit.」
func machinesAtEtcd(string) machineKeeper { return nil }
