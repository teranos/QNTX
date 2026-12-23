package server

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"go.uber.org/zap"

	"github.com/teranos/QNTX/internal/admission"
	"github.com/teranos/QNTX/server/auth"
)

// "i know what i am agreeing to"
//
// 「[Opus 5.6] The node's own route is opened by no yes, so none is asked for and the refusal」
// 「[Opus 5.6] says where it opens. A plugin's route is still put before the person.」
func TestAPersonIsAskedOnlyForWhatTheirYesOpens(t *testing.T) {
	s := bareNode()
	s.logger = zap.NewNop().Sugar()
	s.pluginRoutes.Store("hello-world", true)
	refused := admission.Granted(auth.Admission{Identity: "apple:person"}, auth.LevelSuper, nil, false, admission.Words{})

	assert.Contains(t, s.tellLayeOutOfReach(refused, "http:github:runs"), "Tablet of Reach")
	assert.Empty(t, s.tellLayeOutOfReach(refused, "http:hello-world:greet"))
}
