package runtime

import (
	"testing"

	"agentflow/internal/loopcore"
)

func TestOpenCodeCollectsAcceptedTurnWhenTitleIsHidden(t *testing.T) {
	a, _, seat, message := apiAdapterFixture(t)
	if _, err := a.Submit(t.Context(), seat, message); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CMUX_FAKE_API_HOME", "1")
	if state, err := a.Inspect(t.Context(), seat); err != nil || !state.Verified {
		t.Fatal("responsive layout invalidated the established session binding", state, err)
	}
	reply, event, err := a.WorkflowReply(t.Context(), seat, message, loopcore.Cursor{Revision: 1, DispatchID: message.ID})
	if err != nil || reply.Status != "DONE" || event.Kind != "handoff" {
		t.Fatal(reply, event, err)
	}
}
