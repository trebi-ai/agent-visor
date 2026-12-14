package agentvisor

import (
	"encoding/json"
	"reflect"
	"testing"

	agentwire "github.com/trebi-ai/agent-wire"
)

func TestLimitWindowBelowRoundTrip(t *testing.T) {
	t.Parallel()
	in := agentwire.Event{Type: agentwire.EventLimits, Limits: &agentwire.Limits{Windows: []agentwire.LimitWindow{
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

func TestBackgroundRoundTrip(t *testing.T) {
	t.Parallel()
	for _, n := range []int{0, 2} {
		in := agentwire.Event{Type: agentwire.EventStatus, Background: &n}
		data, err := json.Marshal(wireEvent(in))
		if err != nil {
			t.Fatal(err)
		}
		var back Event
		if err := json.Unmarshal(data, &back); err != nil {
			t.Fatal(err)
		}
		out, ok := back.Wire()
		if !ok || out.Background == nil || *out.Background != n {
			t.Fatalf("round trip of %d: %s %+v", n, data, out.Background)
		}
	}
	out, _ := wireEvent(agentwire.Event{Type: agentwire.EventStatus}).Wire()
	if out.Background != nil {
		t.Fatalf("no count became %d", *out.Background)
	}
}

func TestUsageFieldsRoundTrip(t *testing.T) {
	t.Parallel()
	full := agentwire.Usage{}
	rv := reflect.ValueOf(&full).Elem()
	for i := range rv.NumField() {
		f := rv.Field(i)
		switch f.Kind() {
		case reflect.Int64:
			f.SetInt(int64(i + 1))
		case reflect.Float64:
			f.SetFloat(float64(i) + 0.5)
		case reflect.String:
			f.SetString(rv.Type().Field(i).Name + "-x")
		default:
			t.Fatalf("agentwire.Usage.%s has a kind that the test does not set: %s", rv.Type().Field(i).Name, f.Kind())
		}
	}
	other := full
	other.Model = "other-model"
	for name, in := range map[string]agentwire.Event{
		"usage":  {Type: agentwire.EventUsage, Usage: &full},
		"result": {Type: agentwire.EventResult, Result: &agentwire.Result{Usage: full, Models: []agentwire.Usage{full, other}}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			data, err := json.Marshal(wireEvent(in))
			if err != nil {
				t.Fatal(err)
			}
			var back Event
			if err := json.Unmarshal(data, &back); err != nil {
				t.Fatal(err)
			}
			out, ok := back.Wire()
			if !ok {
				t.Fatal("not a wire event")
			}
			switch {
			case in.Usage != nil && (out.Usage == nil || *out.Usage != *in.Usage):
				t.Fatalf("usage: %+v, want %+v", out.Usage, in.Usage)
			case in.Result != nil && (out.Result == nil || out.Result.Usage != in.Result.Usage || !reflect.DeepEqual(out.Result.Models, in.Result.Models)):
				t.Fatalf("result: %+v, want %+v", out.Result, in.Result)
			}
		})
	}
	t.Run("names", func(t *testing.T) {
		t.Parallel()
		ours, theirs := reflect.TypeFor[Usage](), reflect.TypeFor[agentwire.Usage]()
		for i := range theirs.NumField() {
			name := theirs.Field(i).Name
			if _, ok := ours.FieldByName(name); !ok {
				t.Errorf("Usage has no field %s of agentwire.Usage", name)
			}
		}
	})
}
