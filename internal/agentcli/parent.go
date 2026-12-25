package agentcli

import (
	"context"
	"time"

	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/monkeyWie/reignhub/internal/delegation"
	"github.com/monkeyWie/reignhub/internal/provider"
)

type origin struct{ agent, session, turn string }

func (s *Server) latest(ctx context.Context, p origin) (provider.Turn, provider.Session, bool, error) {
	var history provider.Transcript
	r := control.Request{Method: "transcript", Provider: p.agent, Session: p.session, RecentTurns: 1, HistoryItems: 100}
	if err := s.call(ctx, control.LocalTarget, r, &history); err != nil {
		return provider.Turn{}, provider.Session{}, false, err
	}
	if len(history.Turns) == 0 || history.Session.ID != p.session {
		return provider.Turn{}, provider.Session{}, false, nil
	}
	if q := history.Queue; q != nil && (len(q.Messages) > 0 || q.State != "ready") {
		return provider.Turn{}, provider.Session{}, false, nil
	}
	turn := history.Turns[len(history.Turns)-1]
	return turn, history.Session, turn.ID != "", nil
}

// A thread ID alone is not proof of origin for a Codex conversation.
// Require the active command for this specific route in the live transcript.
func executing(turn provider.Turn, args []string) bool {
	want := delegation.CommandRoute(args)
	if want == (delegation.Route{}) {
		return false
	}
	for _, item := range turn.Items {
		if delegation.ActiveRoute(item) == want {
			return true
		}
	}
	return false
}

func (s *Server) parent(ctx context.Context, r request) (origin, provider.Session) {
	a, id := delegation.Resolve(r.Origin)
	if r.Origin == "" && r.Thread != "" {
		a, id = "codex-app", r.Thread
	}
	if id == "" {
		return origin{}, provider.Session{}
	}
	p := origin{agent: a, session: id}
	read, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	var check delegation.CommandCheck
	if a == "codex-app" {
		check = delegation.CommandCheck{Session: id, Route: delegation.CommandRoute(r.Args)}
		read = delegation.WithCommandCheck(read, &check)
	}
	turn, session, ok, _ := s.latest(read, p)
	if !ok || (turn.Status != "inProgress" && turn.Status != "running") || (a == "codex-app" && check.VerifiedTurn != turn.ID && !executing(turn, r.Args)) {
		return origin{}, provider.Session{}
	}
	p.turn = turn.ID
	return p, session
}
