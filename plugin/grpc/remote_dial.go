package grpc

import (
	"math"

	errors "github.com/teranos/sacred-error"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

// 「[Opus 5.5] readAnsweredWhole is what a plugin takes in one answer: as much as the node」
// 「[Opus 5.5] sends in one, which is gRPC's own most. A read of the store has no pages, so an」
// 「[Opus 5.5] answer a plugin would not take is a read it can never make.」
const readAnsweredWhole = math.MaxInt32

// dialService connects to a service the node serves on its own loopback, which
// is why no transport credentials stand behind it. service is the name the
// error says.
func dialService(endpoint, service string) (*grpc.ClientConn, error) {
	conn, err := grpc.NewClient(endpoint,
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithDefaultCallOptions(grpc.MaxCallRecvMsgSize(readAnsweredWhole)),
	)
	if err != nil {
		return nil, errors.Wrapf(err, "failed to connect to %s gRPC endpoint", service)
	}
	return conn, nil
}
