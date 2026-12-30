package usage

import (
	"testing"
	"time"
)

func TestVideoCreditsStayWithTheirCall(t *testing.T) {
	pageHome(t)
	t.Cleanup(restartLog)
	r := Record{Time: time.Now(), Operation: "generate_content", Provider: "workbuddy", Model: "kling-video-v3", Status: 200, RouteID: 1}
	Append(r)
	StartVideo("first", r)
	r.RouteID = 2
	Append(r)
	StartVideo("second", r)
	before := readLogSnapshot()
	FinishVideo("second", 0)
	FinishVideo("second", 60)
	FinishVideo("unknown", 80)
	restartLog()
	FinishVideo("first", 1.5)
	restartLog()
	var costs []float64
	Visit(time.Time{}, func(r Record) {
		if r.Credits == nil {
			t.Fatalf("route %d has no credits", r.RouteID)
		}
		costs = append(costs, *r.Credits)
	})
	if len(costs) != 2 || costs[0] != 1.5 || costs[1] != 0 {
		t.Fatalf("credits %v", costs)
	}
	before.visit(time.Time{}, func(r Record) {
		if r.Credits != nil {
			t.Fatal("an earlier snapshot changed")
		}
	})
}
