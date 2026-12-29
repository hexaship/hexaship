package plan

import "testing"

func TestValidateGoal(t *testing.T) {
	good := `{"milestones":[{"title":"A","summary":"s","tickets":[{"title":"t","body":"b","done_when":"d"}]}]}`
	if _, err := validateGoal([]byte(good)); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{``, `{"milestones":[]}`, `{"milestones":[{"title":"A","summary":"s","tickets":[]}]}`,
		`{"milestones":[{"title":"A","summary":"s","tickets":[{"title":"t","body":"b","done_when":""}]}]}`} {
		if _, err := validateGoal([]byte(bad)); err == nil {
			t.Fatal("accepted " + bad)
		}
	}
}
