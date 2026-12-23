package parity

import (
	rnsv1 "github.com/teranos/ios-common/rns/v1"
)

// "this will need to be a QNTX Signum, so very likely is that Agents would actually bbe using that more than the actual D cli, but the cli is still usefull for reference i would say"

// 「[Opus 5.5] RNSSaysFile is where make says writes what the remote-notification-service」
// 「[Opus 5.5] contract's generated Go says of each message, field and method.」
const RNSSaysFile = "server/rns.says.json"

// 「[Opus 5.5] RNSGoSays is what the contract's generated Go says of rns.v1, by full name.」
// 「[Opus 5.5] pb is rns.pb.go, and connect rnsv1connect/rns.connect.go, whose client」
// 「[Opus 5.5] interface carries each method's.」
func RNSGoSays(pb, connect []byte) (map[string]string, error) {
	return GoSays(rnsv1.File_rns_v1_rns_proto, "ActivityService", "ActivityServiceClient", false, pb, connect)
}
