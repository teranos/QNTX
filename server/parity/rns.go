package parity

import (
	rnsv1 "github.com/teranos/ios-common/rns/v1"
)

// "this will need to be a QNTX Signum, so very likely is that Agents would actually bbe using that more than the actual D cli, but the cli is still usefull for reference i would say"

// RNSSaysFile is where make says writes what the remote-notification-service
// contract's generated Go says of each message, field and method.
const RNSSaysFile = "server/rns.says.json"

// RNSGoSays is what the contract's generated Go says of rns.v1, by full name.
// pb is rns.pb.go, and connect rnsv1connect/rns.connect.go, whose client
// interface carries each method's.
func RNSGoSays(pb, connect []byte) (map[string]string, error) {
	return GoSays(rnsv1.File_rns_v1_rns_proto, "ActivityService", "ActivityServiceClient", false, pb, connect)
}
