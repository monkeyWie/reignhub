package hubui

import "time"

// Retry only idempotent attachment work. Backoff holds no queue slot. After
// this short burst, a verified reconnect or session entry can wake it again.
type transferRetry struct {
	attempts int
	stop     func() bool
}

func (r *transferRetry) cancel() {
	if r.stop != nil {
		r.stop()
		r.stop = nil
	}
}

func (r *transferRetry) schedule(s *State, target string, resume func()) {
	r.cancel()
	delays := [...]time.Duration{2 * time.Second, 6 * time.Second, 20 * time.Second}
	if r.attempts >= len(delays) || s.ctx.Err() != nil || !s.connectionReady(target) {
		return
	}
	delay := delays[r.attempts]
	r.attempts++
	r.stop = s.cx.AfterFunc(delay, func() {
		r.stop = nil
		if s.ctx.Err() == nil && s.connectionReady(target) {
			resume()
		}
	})
}

func (s *State) resumeTransfers(target, sessionKey string) {
	if s.ctx.Err() != nil || !s.connectionReady(target) {
		return
	}
	resume := func(uploads []*Upload, current bool) {
		for _, u := range uploads {
			if u.Target == target && (u.Status == "failed" || current && u.Status == "restored") {
				u.retry.attempts = 0
				s.upload(u)
			}
		}
	}
	if target == s.target {
		resume(s.uploads, true)
	}
	if sessionKey == "" {
		// A device can recover while the user is in a different conversation.
		for key, d := range s.drafts {
			if key != s.key() {
				resume(d.Uploads, false)
			}
		}
	}
	if s.downloads.tasks == nil {
		return
	}
	for _, task := range s.downloads.tasks.GetUntracked() {
		if task.target == target && (sessionKey == "" || task.sessionKey == sessionKey) && task.canResume() {
			task.retry.attempts = 0
			s.queueDownload(task)
		}
	}
}
