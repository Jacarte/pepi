package task

import (
	"strings"
	"testing"
)

func TestGoTasksHaveDirNames(t *testing.T) {
	for i, tc := range goTaskCases {
		if GoTasks[i].Name != tc.dir {
			t.Fatalf("GoTasks[%d].Name = %q, want %q", i, GoTasks[i].Name, tc.dir)
		}
	}
}

func TestSelectFixTasks(t *testing.T) {
	got, err := SelectFixTasks(GoTasks, nil)
	if err != nil || len(got) != len(GoTasks) {
		t.Fatalf("no filter: got %d tasks, %v", len(got), err)
	}
	got, err = SelectFixTasks(GoTasks, []string{"g1"})
	if err != nil || len(got) != 1 || got[0].Name != "g1" {
		t.Fatalf("g1: got %+v, %v", got, err)
	}
	_, err = SelectFixTasks(GoTasks, []string{"g9"})
	if err == nil || !strings.Contains(err.Error(), `unknown task "g9"`) || !strings.Contains(err.Error(), "g1, g2, g3, g4, g5") {
		t.Fatalf("unknown name: got %v", err)
	}
}

func TestGoRunIDSuffix(t *testing.T) {
	if got := GoRunIDSuffix(nil); got != "" {
		t.Fatalf("no filter: got %q, want empty", got)
	}
	if got := GoRunIDSuffix([]string{"g1", "g3"}); got != "@only=g1,g3" {
		t.Fatalf("filter: got %q", got)
	}
}

func TestDiscoveryTasksSelectAndSuffix(t *testing.T) {
	got, err := SelectFixTasks(DiscoveryTasks, []string{"g1", "g3"})
	if err != nil || len(got) != 2 || got[0].Name != "g1" || got[1].Name != "g3" {
		t.Fatalf("g1,g3: got %+v, %v", got, err)
	}
	if got := GoRunIDSuffix([]string{"g1", "g3"}); got != "@only=g1,g3" {
		t.Fatalf("discovery filter suffix: got %q", got)
	}
	_, err = SelectFixTasks(DiscoveryTasks, []string{"g9"})
	if err == nil || !strings.Contains(err.Error(), `unknown task "g9"`) {
		t.Fatalf("unknown name: got %v", err)
	}
}
