package hubui

import (
	"context"
	"errors"
	"reflect"
	"slices"

	"time"

	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/monkeyWie/reignhub/internal/device"
	"github.com/monkeyWie/reignhub/internal/provider"
)

type quotaSubmission struct {
	route                                       usageRoute
	key, session, method, model, draft, account string
	generation                                  uint64
	reset                                       int64
	extra                                       Object
}

func (s *State) quotaBusy() bool {
	return s.actionPending("quota-send:" + s.key())
}

func (s *State) quotaLimited() bool {
	s.read()
	if s.selected == nil || !s.agentCapability("usage") {
		return false
	}
	turns := objects(s.transcript["turns"])
	var lastID, code string
	if len(turns) != 0 {
		last := turns[len(turns)-1]
		lastID = str(last, "id")
		if str(last, "status") == "failed" {
			code = str(last, "failureCode")
			if group := str(last, "quotaGroup"); group != "" && group != provider.AntigravityQuotaGroup(s.model) {
				code = ""
			}
		}
	}
	// A synchronous refusal has no Agent turn. Only use it while it is
	// still the newest submission for this model and conversation.
	if pending := s.outgoing[s.key()]; len(pending) > 0 {
		m := pending[len(pending)-1]
		if m.Status == "failed" && m.PreviousTurn == lastID && m.Model == s.model && m.FailureCode != "" {
			code = m.FailureCode
		}
	}
	// A prior full meter must not offer a timed send for a billing refusal.
	if provider.FailureMessage(code) != "" {
		return code == provider.UsageLimitExceeded
	}
	route := usageRoute{s.target, str(s.selected, "providerId")}
	return usageForSchedule(s.usageSnapshots[route], s.model).Exhausted
}

func (s *State) quotaResetAt() int64 {
	s.read()
	if p := s.quotaPrompt; p != nil && p.key == s.key() {
		return p.reset
	}
	return 0
}

func (s *State) dismissQuotaSend() {
	s.quotaPrompt = nil
	if s.dialog.GetUntracked() == "quota-send" {
		s.dialog.Set("")
	}
}

func (s *State) quotaError(message string) {
	s.error = message
	s.failure = &sessionOperationError{cause: errors.New(message), target: s.target, provider: str(s.selected, "providerId"), session: str(s.selected, "id"), method: "quota.schedule"}
	s.changed()
}

// Capture the message exactly as a normal send would, including structured
// references and uploaded IDs. No local delivery row exists until a real send.
func (s *State) quotaPayload() Object {
	d := s.drafts[s.key()]
	d.Text, d.Model, d.Uploads = s.draft.GetUntracked(), s.model, s.uploads
	return quotaDraftPayload(d)
}
func quotaDraftPayload(d draftState) Object {
	body := d.submission()
	ids := make([]string, 0, len(d.Uploads))
	for _, u := range d.Uploads {
		ids = append(ids, u.ID)
	}
	extra := Object{"text": body.text, "attachments": ids, "model": d.Model}
	d.References.apply(extra, body.spans)
	return extra
}

func (p *quotaSubmission) current(s *State) bool {
	return p.key == s.key() && p.generation == s.sessionGeneration && p.model == s.model &&
		p.draft == s.draft.GetUntracked() && s.references(false).match(s.referenceRoute(false)) && reflect.DeepEqual(p.extra, s.quotaPayload())
}

func (s *State) checkQuotaSend(method string) {
	p := &quotaSubmission{
		route: usageRoute{s.target, str(s.selected, "providerId")}, key: s.key(), generation: s.sessionGeneration,
		session: str(s.selected, "id"), method: method, model: s.model, draft: s.draft.GetUntracked(), extra: s.quotaPayload(),
	}
	cached := s.usageSnapshots[p.route]
	p.account = cached.AccountKey
	status := usageForSchedule(cached, p.model)
	if status.Known && status.Exhausted && status.AccountKey != "" && status.ResetsAt > time.Now().Unix() {
		s.error, s.failure = "", nil
		p.reset = status.ResetsAt
		s.quotaPrompt = p
		s.dialog.Set("quota-send")
		s.changed()
		return
	}
	if cached.RetryAt > time.Now().UnixMilli() {
		s.quotaError(s.messages().QuotaReadFailed())
		return
	}
	s.runActionResult(s.ctx, "quota-send:"+p.key, true, func(ctx context.Context) (any, error) {
		ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		u, ok := fetchUsage(ctx, s.api, p.route, Object{"forSend": true})
		if !ok {
			return nil, provider.ErrUnavailable
		}
		return u, nil
	}, func(v any, err error) {
		if s.key() != p.key || s.sessionGeneration != p.generation || s.dialog.GetUntracked() != "" {
			return
		}
		l := s.messages()
		if !p.current(s) || !s.canSendMethod(method) {
			s.quotaError(l.QuotaDraftChanged())
			return
		}
		u, _ := v.(provider.Usage)
		if err == nil {
			s.observeUsage(p.route, u)
		}
		status := u.Quota(p.model)
		if err != nil || !status.Known {
			s.quotaError(l.QuotaReadFailed())
			return
		}
		if p.account != "" && p.account != status.AccountKey {
			s.quotaError(l.QuotaAccountChanged())
			return
		}
		if !status.Exhausted {
			// The previous turn can still show a quota error after recovery.
			// Use the normal send path without recursively triggering a check.
			s.sendNow(method)
			return
		}
		if status.ResetsAt <= time.Now().Unix() || status.AccountKey == "" {
			s.quotaError(l.QuotaResetUnknown())
			return
		}
		p.reset, p.account = status.ResetsAt, status.AccountKey
		s.quotaPrompt = p
		s.dialog.Set("quota-send")
	})
}

func (s *State) confirmQuotaSend() {
	p := s.quotaPrompt
	if p == nil || s.quotaBusy() {
		return
	}
	s.dismissQuotaSend()
	l := s.messages()
	if !p.current(s) || !s.canSendMethod(p.method) {
		s.quotaError(l.QuotaDraftChanged())
		return
	}
	if s.usageSnapshots[p.route].AccountKey != p.account {
		s.quotaError(l.QuotaAccountChanged())
		return
	}
	if current := usageForSchedule(s.usageSnapshots[p.route], p.model); p.reset <= time.Now().Unix() || !current.Exhausted || current.ResetsAt != p.reset {
		s.checkQuotaSend(p.method)
		return
	}
	id := device.Random()
	extra := copyObject(p.extra)
	extra["params"] = Object{"id": id, "resetsAt": p.reset, "accountKey": p.account}
	s.runActionResult(s.ctx, "quota-send:"+p.key, true, func(ctx context.Context) (any, error) {
		return rpc(ctx, s.api, p.route.target, p.route.provider, p.session, "quota.schedule", extra)
	}, func(v any, err error) {
		row := object(v)
		if err != nil || str(row, "id") != id {
			if s.key() == p.key {
				if err == nil || control.OutcomeUnknown(err) {
					s.quotaError(l.QuotaScheduleUnknown())
					s.refreshQuotaList()
				} else {
					s.quotaError(l.QuotaScheduleFailed())
				}
			}
			return
		}
		// A confirmed reservation consumes only the exact submitted draft.
		if p.current(s) {
			s.consumeDraft()
		} else if s.key() != p.key {
			d, ok := s.drafts[p.key]
			if ok && d.Text == p.draft && d.Model == p.model && reflect.DeepEqual(p.extra, quotaDraftPayload(d)) {
				d.Text, d.History, d.References, d.Uploads = "", nil, nil, nil
				s.drafts[p.key] = d
				if s.draftWriter != nil {
					s.writeDraft(p.route.target, p.route.provider, p.session, d)
				}
			}
		}
		if s.key() == p.key {
			rows := s.quotaRows()
			if !slices.ContainsFunc(rows, func(v Object) bool { return str(v, "id") == id }) {
				s.setQuotaRows(append(slices.Clone(rows), row))
			}
		}
	})
}
