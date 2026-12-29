package github

import (
	"context"
	"os"
	"strings"
	"testing"
)

// The last look before a merge: a check that failed or has not finished by then stops it, whatever was seen earlier.
func TestMergeRefusesAFailedOrPendingCheck(t *testing.T) {
	for name, c := range map[string]struct{ rollup, says string }{
		"failed":         {`{"__typename":"CheckRun","status":"COMPLETED","conclusion":"FAILURE"}`, "failed"},
		"cancelled":      {`{"__typename":"CheckRun","status":"COMPLETED","conclusion":"CANCELLED"}`, "failed"},
		"status error":   {`{"__typename":"StatusContext","state":"ERROR"}`, "failed"},
		"running":        {`{"__typename":"CheckRun","status":"IN_PROGRESS","conclusion":""}`, "running"},
		"status pending": {`{"__typename":"StatusContext","state":"PENDING"}`, "running"},
		"status waiting": {`{"__typename":"StatusContext","state":"EXPECTED"}`, "running"},
	} {
		body := strings.Replace(prJSON("abc1234", "OPEN"), `"statusCheckRollup":[`, `"statusCheckRollup":[`+c.rollup+`,`, 1)
		log, pr := fake(t, body)
		appInUse(t)
		err := New().Merge(context.Background(), "o/n", 7, "abc1234", "A change")
		if err == nil || !strings.Contains(err.Error(), c.says) || strings.Contains(logText(log), "pr merge") {
			t.Errorf("%s: %v\n%s", name, err, logText(log))
		}
		os.Remove(pr)
	}
}
