package agents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/monkeyWie/reignhub/internal/provider"
	"github.com/monkeyWie/reignhub/internal/rpc"
)

// A hosted runtime asks its client before every account-model request. The
// server waits on this reply, so the work runs off the transport's read loop.
// It gives up after 180 seconds; the first answer may wait for the user to
// allow access to the OS credential vault.
const zcodeAuthTimeout = 150 * time.Second

// zcodeNoAccountAuth is a fixed sentence: the runtime returns it as the turn's
// error, and native diagnostics can carry request bodies.
const zcodeNoAccountAuth = "ReignHub has no request credential for this ZCode account model"

type zcodeRuntimeHeadersAsk struct {
	RequestID, SessionID, ProviderID                      string
	ModelSelection                                        zcodeModelRef
	AccountAccess                                         *struct{ AccountType, Mode string }
	ExpectedAccountScope, RejectedProjectTokenFingerprint string
}

// zcodeRequestAuth is the per-request material the runtime applies as headers.
// It lives in memory for one model request and is never persisted or logged.
type zcodeRequestAuth struct {
	APIKey       string `json:"apiKey"`
	APIKeyID     string `json:"apiKeyId,omitempty"`
	AccountScope string `json:"accountScope,omitempty"`
}

// serve answers the requests a hosted app-server directs at its client. The
// observer runs on the transport's read loop: only replies that cannot wait
// are written inline; everything else gets its own goroutine.
func (r *zcodeRuntime) serve(method string, raw json.RawMessage, reply func(context.Context, any) error) {
	switch method {
	case "session/requestRuntimePreferences":
		r.reply(reply, r.preferences())
	case "session/readReplyLanguage":
		r.reply(reply, map[string]any{"language": nil})
	case "interaction/requestPermission":
		if ctx := r.turnContext(); ctx != nil {
			go r.permission(ctx, raw, reply)
		} else {
			r.reply(reply, map[string]string{"decision": "deny"})
		}
	case "interaction/requestUserInput":
		if ctx := r.turnContext(); ctx != nil {
			go r.userInput(ctx, raw, reply)
		} else {
			r.reply(reply, map[string]string{"action": "decline"})
		}
	case "interaction/requestProviderRuntimeHeaders":
		go r.runtimeHeaders(raw, reply)
	case "interaction/requestCredentialCipher":
		go r.credentialCipher(raw, reply)
	case "interaction/requestOfficialMcpAuthHeaders":
		// Official cloud tools then report a permission error of their own.
		r.reply(reply, map[string]any{"ok": false, "reason": "official_auth_unavailable"})
	default:
		r.reply(reply, &rpc.Error{Code: -32601, Message: "Unsupported ZCode client request"})
	}
}

func (r *zcodeRuntime) reply(reply func(context.Context, any) error, result any) {
	ctx, cancel := context.WithTimeout(r.host.life, 2*time.Second)
	defer cancel()
	_ = reply(ctx, result)
}

func (r *zcodeRuntime) turnContext() context.Context {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.turnCtx
}

// preferences answers the handshake that blocks session creation. Questions
// reach the controller instead of being resolved server-side, and background
// agents stay in the turn: a result that arrives after this executor closed
// would be lost. The memory setting follows the desktop's own gate.
func (r *zcodeRuntime) preferences() map[string]bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	p := map[string]bool{"nativeSearchEnhancementsEnabled": false, "askUserQuestionAutoResolutionEnabled": false}
	if r.preferencesLevel < 2 {
		p["memoryEnabled"] = r.memory
	}
	if r.preferencesLevel < 1 {
		p["agentAlwaysBackgroundEnabled"] = false
	}
	return p
}

// zcodeUnrecognizedPreference reports a runtime that rejected a preference it
// has no schema for. Open then narrows the reply and creates once more.
func zcodeUnrecognizedPreference(err error) bool {
	var refused *rpc.Error
	return errors.As(err, &refused) && strings.Contains(string(refused.Data), "unrecognized_keys")
}

type zcodePermissionOption struct {
	OptionID, Kind, Name string
	Response             json.RawMessage
}

// Only one-time outcomes reach the controller. Session and project grants
// modify what ZCode asks later, so they stay with the user in ZCode itself.
func (r *zcodeRuntime) permission(ctx context.Context, raw json.RawMessage, reply func(context.Context, any) error) {
	var req struct {
		SessionID, ToolName string
		Options             []zcodePermissionOption
	}
	response := any(map[string]string{"decision": "deny"})
	r.mu.Lock()
	id := r.native
	r.mu.Unlock()
	if json.Unmarshal(raw, &req) != nil || req.SessionID != id || id == "" {
		r.reply(reply, response)
		return
	}
	var options []permissionOption
	responses := map[string]json.RawMessage{}
	for _, o := range req.Options {
		switch o.Kind {
		case "allow_once":
			options = append(options, permissionOption{o.OptionID, o.Name, "allow_once"})
		case "deny":
			options = append(options, permissionOption{o.OptionID, o.Name, "reject_once"})
		default:
			continue
		}
		responses[o.OptionID] = o.Response
	}
	if len(options) == 0 {
		r.reply(reply, response)
		return
	}
	choice, err := r.host.permission(ctx, r.localID, req.ToolName, options)
	if err != nil {
		r.reply(reply, response)
		return
	}
	for _, o := range options {
		if o.ID != choice {
			continue
		}
		// Echo the option's own answer; the runtime keyed it by this exact ID.
		if own := zcodePermissionResponse(responses[o.ID]); own != nil {
			response = own
		} else if o.Kind == "allow_once" {
			response = map[string]string{"decision": "allow"}
		}
	}
	r.reply(reply, response)
}

func zcodePermissionResponse(raw json.RawMessage) map[string]any {
	var response map[string]any
	if json.Unmarshal(raw, &response) != nil {
		return nil
	}
	switch response["decision"] {
	case "allow", "deny":
		delete(response, "permissionUpdates") // never a lasting rule from here
		return response
	}
	return nil
}

// userInput routes a plan approval or a set of questions to the controller.
// Each option answers with the value the runtime attached to it; free text is
// feedback on a plan and a custom answer to a question.
func (r *zcodeRuntime) userInput(ctx context.Context, raw json.RawMessage, reply func(context.Context, any) error) {
	var req struct {
		SessionID, ToolName, Prompt string
		Questions                   []struct {
			Question, Header string
			Options          []struct{ Label, Value, Description string }
		}
		Schema struct{ Interaction, ToolName string }
	}
	r.mu.Lock()
	id := r.native
	r.mu.Unlock()
	if json.Unmarshal(raw, &req) != nil || req.SessionID != id || id == "" || len(req.Questions) == 0 {
		r.reply(reply, map[string]string{"action": "decline"})
		return
	}
	plan := req.Schema.Interaction == "plan_approval"
	questions := make([]provider.Question, 0, len(req.Questions))
	for i, q := range req.Questions {
		question := provider.Question{ID: fmt.Sprintf("q%d", i), Header: q.Header, Question: q.Question}
		for _, o := range q.Options {
			question.Options = append(question.Options, provider.QuestionOption{Label: o.Label, Description: o.Description})
		}
		questions = append(questions, question)
	}
	decision, err := r.host.requestQuestions(ctx, r.localID, req.ToolName, req.Prompt, questions, !plan)
	if err != nil || decision.Decision != "input" && !(decision.Decision == "skip" && !plan) {
		r.reply(reply, map[string]string{"action": "cancel"})
		return
	}
	answers := map[string]string{}
	for i, q := range req.Questions {
		values := decision.Answers[questions[i].ID].Answers
		if len(values) == 0 {
			continue
		}
		answer := strings.TrimSpace(values[0])
		for _, o := range q.Options {
			if o.Label == answer {
				answer = o.Value
				break
			}
		}
		answers[q.Question] = answer
	}
	if plan {
		// "approve" exits plan mode; any other text is returned as feedback.
		if answer := answers[req.Questions[0].Question]; answer != "" {
			r.reply(reply, map[string]any{"action": "accept", "content": map[string]string{"answer_0": answer}})
		} else {
			r.reply(reply, map[string]string{"action": "decline"})
		}
		return
	}
	// An accepted form without answers is the runtime's explicit instruction to
	// continue unaided; a missing content would read as an outdated client.
	r.reply(reply, map[string]any{"action": "accept", "content": map[string]any{"answers": answers}})
}

func (r *zcodeRuntime) runtimeHeaders(raw json.RawMessage, reply func(context.Context, any) error) {
	var ask zcodeRuntimeHeadersAsk
	if json.Unmarshal(raw, &ask) != nil || ask.RequestID == "" {
		r.reply(reply, map[string]any{"headersApplied": false, "errorMessage": "Malformed runtime headers request"})
		return
	}
	auth := r.host.zcodeAuth
	if auth == nil {
		// No source is configured on this host; the turn reports the generic
		// failure, and the runtime carries the sentence below itself.
		r.authFailed(nil)
		r.reply(reply, map[string]any{"headersApplied": false, "errorMessage": zcodeNoAccountAuth})
		return
	}
	ctx, cancel := context.WithTimeout(r.host.life, zcodeAuthTimeout)
	defer cancel()
	material, err := auth.requestAuth(ctx, ask)
	if err != nil {
		// The contract is a fixed, non-sensitive reason: the runtime repeats it
		// as the turn's error and native diagnostics may be shown to the user.
		// The same reason names the outcome of the turn here, without relying
		// on how the runtime words its failure.
		r.authFailed(zcodeAuthFailure(err))
		r.reply(reply, map[string]any{"headersApplied": false, "errorMessage": err.Error()})
		return
	}
	if material.APIKey == "" {
		r.authFailed(zcodeAuthFailure(&zcodeTokenError{"project_token_login_required"}))
		r.reply(reply, map[string]any{"headersApplied": false, "errorMessage": zcodeNoAccountAuth})
		return
	}
	r.authFailed(nil)
	r.reply(reply, map[string]any{"headersApplied": true, "requestAuth": material})
}

// credentialCipher serves the runtime's store operations. Declining with the
// runtime's own "storage unavailable" result keeps a stored login intact; an
// invalid payload would make it treat the entry as corrupt.
// authFailed remembers why the runtime could not be given request
// credentials for the open turn, or clears it once an answer was served.
func (r *zcodeRuntime) authFailed(err error) {
	r.mu.Lock()
	r.authFailure = err
	r.mu.Unlock()
}

func (r *zcodeRuntime) credentialCipher(raw json.RawMessage, reply func(context.Context, any) error) {
	var op struct{ RequestID, Operation, Value string }
	if json.Unmarshal(raw, &op) != nil || op.RequestID == "" {
		r.reply(reply, &rpc.Error{Code: -32601, Message: "credential cipher request missing requestId"})
		return
	}
	auth := r.host.zcodeAuth
	if auth == nil {
		r.reply(reply, zcodeCipherUnavailable(op.RequestID))
		return
	}
	ctx, cancel := context.WithTimeout(r.host.life, zcodeAuthTimeout)
	defer cancel()
	value, err := auth.cipher(ctx, op.Operation, op.Value)
	if err != nil {
		r.reply(reply, zcodeCipherUnavailable(op.RequestID))
		return
	}
	r.reply(reply, map[string]any{"requestId": op.RequestID, "result": map[string]any{"ok": true, "value": value}})
}

func zcodeCipherUnavailable(requestID string) map[string]any {
	return map[string]any{"requestId": requestID, "result": map[string]any{
		"ok":    false,
		"error": map[string]string{"code": "CREDENTIAL_SECURE_STORAGE_UNAVAILABLE", "message": "ReignHub cannot access the ZCode credential store"},
	}}
}

func zcodeMemoryEnabled(v2 string) bool {
	var setting struct {
		MemoryEnabled bool `json:"memoryEnabled"`
	}
	if raw, err := os.ReadFile(filepath.Join(v2, "setting.json")); err == nil {
		_ = json.Unmarshal(raw, &setting)
	}
	return setting.MemoryEnabled
}
