package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	errors "github.com/teranos/sacred-error"
)

// 「[Opus 5.6] googleMachine is where a machine at Google is told of itself. It is reached from the machine alone.」
var googleMachine = "http://metadata.google.internal"

// 「[Opus 5.6] googleMachineAnswers is how long that takes at most: it is on the machine, or it is not there.」
const googleMachineAnswers = 5 * time.Second

// "But it makes more sense that google manages google stuff, so, a namespace on G"
//
// 「[Opus 5.6] GoogleRecordToken is how a namespace kept at Google is let in: as what ROOT connected the node as,」
// 「[Opus 5.6] and on a node nobody connected, as the account of the machine it runs on, which Google gives it.」
func (s *QNTXServer) GoogleRecordToken(ctx context.Context) (string, error) {
	_, held, err := s.googleLine()
	if err != nil {
		return "", err
	}
	if held {
		return s.GoogleToken(ctx)
	}
	token, err := googleMachineToken(ctx)
	return token, errors.Wrap(err, "the node is not connected to Google Cloud, and its machine has no account there")
}

func googleMachineToken(ctx context.Context) (string, error) {
	asking, cancel := context.WithTimeout(ctx, googleMachineAnswers)
	defer cancel()
	at := googleMachine + "/computeMetadata/v1/instance/service-accounts/default/token"
	req, err := http.NewRequestWithContext(asking, http.MethodGet, at, nil)
	if err != nil {
		return "", errors.Wrapf(err, "%s could not be asked", at)
	}
	req.Header.Set("Metadata-Flavor", "Google")
	answered, err := googleCalls.Do(req)
	if err != nil {
		return "", errors.Wrapf(err, "%s was not reached", at)
	}
	defer answered.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(answered.Body, 1<<16))
	if err != nil {
		return "", errors.Wrapf(err, "the answer of %s was not read", at)
	}
	if answered.StatusCode != http.StatusOK {
		return "", errors.Newf("%s answered %d: %s", at, answered.StatusCode, strings.TrimSpace(string(raw)))
	}
	var given struct {
		AccessToken string `json:"access_token"`
	}
	// 「[Opus 5.6] What did not parse may hold the token, so it is not said.」
	if err := json.Unmarshal(raw, &given); err != nil {
		return "", errors.Newf("%s answered what is not a token", at)
	}
	if given.AccessToken == "" {
		return "", errors.Newf("%s answered no token", at)
	}
	return given.AccessToken, nil
}
