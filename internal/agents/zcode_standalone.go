package agents

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"

	"github.com/monkeyWie/reignhub/internal/config"
)

// The bundled standalone CLI uses its own account login. app-server asks its
// desktop caller to supply account credentials for these models.
func zcodeBundledCLI(def config.Agent) bool {
	return def.Env["ELECTRON_RUN_AS_NODE"] == "1" && len(def.Args) == 2 && filepath.Base(def.Args[0]) == "zcode.cjs" && def.Args[1] == "app-server"
}

func (r *zcodeRuntime) standalonePrompt(ctx context.Context, text string, paths []string) error {
	if strings.HasPrefix(strings.TrimSpace(text), "/") {
		return errors.New("请在 ZCode 中使用斜杠命令")
	}
	// Headless ZCode defaults to yolo if mode is omitted. Use the session's
	// permission mode, and exclude the workflow tools headless auto-approves.
	r.mu.Lock()
	mode := r.mode
	r.mu.Unlock()
	switch mode {
	case "build", "edit", "plan", "guarded", "yolo":
	default:
		return errors.New("无法确定原 ZCode 会话的权限模式")
	}
	def := r.host.sessionDefinition(r.localID)
	// Feed private text through stdin, outside the OS-visible command line.
	const main = `const {text,paths}=JSON.parse(require('node:fs').readFileSync(0,'utf8'));process.argv.push('--prompt='+text);for(const path of paths||[])process.argv.push('--attach',path);require('node:module').runMain()`
	def.Args = []string{"-e", main, "--", def.Args[0], "--mode", mode, "--disallowed-tools", "CreateWorkflow,AmendWorkflow", "--output-format", "stream-json"}
	native := r.native
	if r.newSession {
		native = ""
	} else {
		def.Args = append(def.Args, "--resume", native)
	}
	life, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd, err := agentCommand(life, def, nil, r.cwd)
	if err != nil {
		return err
	}
	if context := projectDirectoryContext(r.host.additionalDirectories(r.localID)); context != "" {
		text += "\n\n" + context
	}
	input, err := json.Marshal(map[string]any{"text": text, "paths": paths})
	if err != nil {
		return err
	}
	cmd.Stdin = bytes.NewReader(input)
	var diagnostic zcodeStderr
	cmd.Stderr = &diagnostic
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err = cmd.Start(); err != nil {
		return err
	}
	scanner := bufio.NewScanner(out)
	scanner.Buffer(make([]byte, 64<<10), 32<<20)
	complete := false
	var failure error
	for scanner.Scan() {
		var event struct {
			Type, SessionID string
			Payload         zcodeEventPayload
		}
		if json.Unmarshal(scanner.Bytes(), &event) != nil || event.SessionID == "" {
			continue
		}
		if native == "" && (event.Type == "session.created" || event.Type == "turn.started" || event.Type == "result") {
			native = event.SessionID
			if err = r.bindNewSession(native); err != nil {
				cancel()
				_ = cmd.Wait()
				return err
			}
		}
		if event.SessionID != native {
			continue
		}
		switch event.Type {
		case "model.streaming":
			if event.Payload.Kind == "text_delta" {
				r.host.text(r.localID, event.Payload.Delta)
			}
		case "turn.failed":
			failure = event.Payload.failure()
		case "result":
			complete = true
		}
	}
	if scanner.Err() != nil {
		cancel()
	}
	err = cmd.Wait()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if failure != nil && failure != errZCodeTurnFailed {
		return failure
	}
	if err != nil || !complete || failure != nil || scanner.Err() != nil {
		return diagnostic.failure()
	}
	return nil
}
