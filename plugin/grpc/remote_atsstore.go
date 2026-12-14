package grpc

import (
	"context"

	"github.com/teranos/QNTX/ats"
	"github.com/teranos/QNTX/ats/types"
	"github.com/teranos/QNTX/plugin/grpc/protocol"
	errors "github.com/teranos/sacred-error"
	"go.uber.org/zap"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"
)

// RemoteATSStore is a gRPC client wrapper for the attestation store.
// It implements the subset of AttestationStore methods needed by plugins.
type RemoteATSStore struct {
	client    protocol.ATSStoreServiceClient
	conn      *grpc.ClientConn
	authToken string
	logger    *zap.SugaredLogger
	ctx       context.Context // Parent context for cancellation
}

// NewRemoteATSStore creates a gRPC client connection to the ATSStore service.
// The provided context is used for all gRPC operations and enables cancellation.
func NewRemoteATSStore(ctx context.Context, endpoint string, authToken string, logger *zap.SugaredLogger) (*RemoteATSStore, error) {
	conn, err := dialService(endpoint, "ATSStore")
	if err != nil {
		return nil, err
	}

	client := protocol.NewATSStoreServiceClient(conn)

	return &RemoteATSStore{
		client:    client,
		conn:      conn,
		authToken: authToken,
		logger:    logger,
		ctx:       ctx,
	}, nil
}

// Close closes the gRPC connection.
func (r *RemoteATSStore) Close() error {
	return r.conn.Close()
}

// GenerateAndCreateAttestation creates an attestation via gRPC.
func (r *RemoteATSStore) GenerateAndCreateAttestation(ctx context.Context, cmd *types.AsCommand) (*types.As, error) {
	protoCmd, err := sayCommand(cmd)
	if err != nil {
		return nil, err
	}

	req := &protocol.GenerateAttestationRequest{
		AuthToken: r.authToken,
		Command:   protoCmd,
	}

	resp, err := r.client.GenerateAndCreateAttestation(ctx, req)
	if err != nil {
		return nil, errors.Wrap(err, "gRPC GenerateAndCreateAttestation failed")
	}

	if !resp.Success {
		return nil, errors.Newf("failed to generate attestation: %s", resp.Error)
	}

	return resp.Attestation.ToTypes(), nil
}

// "if k took the list in memory and wrote it in one transaction, the drain would go far faster"
//
// 「[Opus 5.5] BatchGenerateAndCreateAttestations creates many attestations, one write for each」
// 「[Opus 5.5] call the node takes in whole, the node naming each, and says how many it」
// 「[Opus 5.5] created: on a failure, how many were created before it.」
func (r *RemoteATSStore) BatchGenerateAndCreateAttestations(ctx context.Context, cmds []*types.AsCommand) (int, error) {
	if len(cmds) == 0 {
		return 0, nil
	}
	protoCmds := make([]*protocol.AttestationCommand, len(cmds))
	for i, cmd := range cmds {
		protoCmd, err := sayCommand(cmd)
		if err != nil {
			return 0, errors.Wrapf(err, "command %d of %d is not sent, nor any of the others", i+1, len(cmds))
		}
		protoCmds[i] = protoCmd
	}

	lots, err := callsUnder(atsStoreCallMost, r.authToken, protoCmds)
	if err != nil {
		return 0, err
	}

	created := 0
	for _, lot := range lots {
		resp, err := r.client.BatchGenerateAndCreateAttestations(ctx, &protocol.BatchGenerateAttestationRequest{
			AuthToken: r.authToken,
			Commands:  lot,
		})
		if err != nil {
			return created, errors.Wrapf(err, "gRPC BatchGenerateAndCreateAttestations failed after %d of %d attestations were created", created, len(cmds))
		}
		created += int(resp.Created)
		if !resp.Success {
			return created, errors.Newf("%d of %d attestations were created: %s", created, len(cmds), resp.Error)
		}
	}
	return created, nil
}

// 「[Opus 5.5] callsUnder splits commands, in order, into calls of at most most bytes each.」
// 「[Opus 5.5] A command no call can hold is refused before any is sent.」
func callsUnder(most int, authToken string, cmds []*protocol.AttestationCommand) ([][]*protocol.AttestationCommand, error) {
	bare := proto.Size(&protocol.BatchGenerateAttestationRequest{AuthToken: authToken})
	var calls [][]*protocol.AttestationCommand
	var call []*protocol.AttestationCommand
	size := bare
	for i, cmd := range cmds {
		each := proto.Size(&protocol.BatchGenerateAttestationRequest{Commands: []*protocol.AttestationCommand{cmd}})
		if bare+each > most {
			return nil, errors.Newf("command %d of %d is %d bytes on the wire, more than the %d one call to the node holds; none is sent", i+1, len(cmds), each, most)
		}
		if size+each > most {
			calls = append(calls, call)
			call, size = nil, bare
		}
		call = append(call, cmd)
		size += each
	}
	if len(call) > 0 {
		calls = append(calls, call)
	}
	return calls, nil
}

// 「[Opus 5.5] sayCommand says a command on the wire: who made it, when, and its version,」
// 「[Opus 5.5] as types.AsCommand names each.」
func sayCommand(cmd *types.AsCommand) (*protocol.AttestationCommand, error) {
	protoCmd := &protocol.AttestationCommand{
		Subjects:   cmd.Subjects,
		Predicates: cmd.Predicates,
		Contexts:   cmd.Contexts,
		Source:     cmd.Source,
	}
	if err := sayActors(cmd, protoCmd); err != nil {
		return nil, err
	}
	if err := sayWhen(cmd, protoCmd); err != nil {
		return nil, err
	}
	if err := sayVersion(cmd, protoCmd); err != nil {
		return nil, err
	}

	attrs, err := protocol.AttributesStruct(cmd.Attributes)
	if err != nil {
		return nil, errors.Wrapf(err, "the attestation of %v is not sent", cmd.Subjects)
	}
	protoCmd.Attributes = attrs
	return protoCmd, nil
}

// sayActors says on the wire who a command names as having made it: its
// actors, or the node. A command naming neither is refused.
func sayActors(cmd *types.AsCommand, protoCmd *protocol.AttestationCommand) error {
	switch by := cmd.By.(type) {
	case types.ActorsNamed:
		protoCmd.By = &protocol.AttestationCommand_ActorsNamed{ActorsNamed: &protocol.ActorNames{Names: by.Actors.All()}}
		return nil
	case types.ByNode:
		protoCmd.By = &protocol.AttestationCommand_ByNode{ByNode: true}
		return nil
	}
	return errors.Newf("the attestation of %v from %s names who made it: its actors, or the node", cmd.Subjects, cmd.Source)
}

// sayWhen says on the wire when a command names it was made: a time, or now.
// A command naming neither is refused.
func sayWhen(cmd *types.AsCommand, protoCmd *protocol.AttestationCommand) error {
	switch when := cmd.When.(type) {
	case types.At:
		protoCmd.When = &protocol.AttestationCommand_Timestamp{Timestamp: when.Time.UnixMilli()}
		return nil
	case types.Now:
		protoCmd.When = &protocol.AttestationCommand_Now{Now: true}
		return nil
	}
	return errors.Newf("the attestation of %v from %s names no time: a time, or now", cmd.Subjects, cmd.Source)
}

// sayVersion says on the wire the version a command names: its own, or the
// registry's. A command naming neither is refused.
func sayVersion(cmd *types.AsCommand, protoCmd *protocol.AttestationCommand) error {
	switch version := cmd.SourceVersion.(type) {
	case types.VersionNamed:
		protoCmd.Version = &protocol.AttestationCommand_SourceVersion{SourceVersion: version.Version.String()}
		return nil
	case types.VersionFromRegistry:
		protoCmd.Version = &protocol.AttestationCommand_VersionFromRegistry{VersionFromRegistry: true}
		return nil
	}
	return errors.Newf("the attestation of %v from %s names no version: its own, or the registry's", cmd.Subjects, cmd.Source)
}

// AttestationExists checks if an attestation exists via gRPC.
func (r *RemoteATSStore) AttestationExists(asid string) bool {
	req := &protocol.AttestationExistsRequest{
		AuthToken: r.authToken,
		Id:        asid,
	}

	resp, err := r.client.AttestationExists(r.ctx, req)
	if err != nil {
		r.logger.Warnw("Failed to check attestation existence", "error", err)
		return false
	}

	return resp.Exists
}

// GetAttestations retrieves attestations via gRPC.
func (r *RemoteATSStore) GetAttestations(filter ats.AttestationFilter) ([]*types.As, error) {
	// Each side of the time range is said on the wire as the filter names
	// it; a side naming neither is refused.
	start, starts, err := filter.TimeStart.At("start")
	if err != nil {
		return nil, err
	}
	end, ends, err := filter.TimeEnd.At("end")
	if err != nil {
		return nil, err
	}
	protoFilter := &protocol.AttestationFilter{
		Actors:     filter.Actors,
		Subjects:   filter.Subjects,
		Predicates: filter.Predicates,
		Contexts:   filter.Contexts,
		Limit:      int32(filter.Limit),
		From:       &protocol.AttestationFilter_UnboundedStart{UnboundedStart: true},
		To:         &protocol.AttestationFilter_UnboundedEnd{UnboundedEnd: true},
	}
	if starts {
		protoFilter.From = &protocol.AttestationFilter_TimeStart{TimeStart: start.UnixMilli()}
	}
	if ends {
		protoFilter.To = &protocol.AttestationFilter_TimeEnd{TimeEnd: end.UnixMilli()}
	}

	req := &protocol.GetAttestationsRequest{
		AuthToken: r.authToken,
		Filter:    protoFilter,
	}

	resp, err := r.client.GetAttestations(r.ctx, req)
	if err != nil {
		return nil, errors.Wrap(err, "gRPC GetAttestations failed")
	}
	if !resp.Success {
		return nil, errors.Newf("the store did not answer the query: %s", resp.Error)
	}

	attestations := make([]*types.As, len(resp.Attestations))
	for i, protoAtt := range resp.Attestations {
		attestations[i] = protoAtt.ToTypes()
	}

	return attestations, nil
}

// CreateAttestation creates an attestation with a pre-generated ID via gRPC.
func (r *RemoteATSStore) CreateAttestation(a *types.As) error {
	protoAtt, err := protocol.AttestationFromTypes(a)
	if err != nil {
		return errors.Wrapf(err, "failed to convert attestation %s to proto", a.ID)
	}

	req := &protocol.CreateAttestationRequest{
		AuthToken:   r.authToken,
		Attestation: protoAtt,
	}

	resp, err := r.client.CreateAttestation(r.ctx, req)
	if err != nil {
		return errors.Wrap(err, "gRPC CreateAttestation failed")
	}

	if !resp.Success {
		return errors.Newf("failed to create attestation: %s", resp.Error)
	}

	return nil
}

// CreateAttestationInbound sends a synced attestation to the remote store.
// For remote stores, this currently maps to CreateAttestation - the remote
// server is responsible for deciding whether to sign based on its context.
func (r *RemoteATSStore) CreateAttestationInbound(a *types.As) error {
	return r.CreateAttestation(a)
}
