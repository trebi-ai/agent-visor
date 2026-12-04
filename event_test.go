package agentvisor

import (
	"encoding/json"
	"reflect"
	"testing"

	agentwire "github.com/trebi-ai/agent-wire"
)

func TestLimitWindowBelowRoundTrip(t *testing.T) {
	t.Parallel()
	in := agentwire.Event{Type: agentwire.EventLimits, Limits: &agentwire.Limits{Plan: "pro", Windows: []agentwire.LimitWindow{
		{Key: "five_hour", Minutes: 300, Below: 90},
		{Key: "weekly", Minutes: 10080, UsedPercent: 12.5},
	}}}
	e := wireEvent(in)
	if e.Limits == nil || e.Limits.Windows[0].Below != 90 || e.Limits.Windows[1].UsedPercent != 12.5 {
		t.Fatalf("visor event: %+v", e.Limits)
	}
	data, err := json.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	var back Event
	if err := json.Unmarshal(data, &back); err != nil {
		t.Fatal(err)
	}
	out, ok := back.Wire()
	if !ok || !reflect.DeepEqual(out.Limits, in.Limits) {
		t.Fatalf("round trip: %+v", out.Limits)
	}
}
