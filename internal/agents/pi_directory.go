package agents

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/monkeyWie/reignhub/internal/config"
)

// Pi RPC opens an existing file, but has no command to enumerate files.
// The default store partitions by cwd. A custom session-dir is flat.
func piSessionDirectory(def config.Agent) (root string, flat bool, err error) {
	env := func(key string) string {
		if v, ok := def.Env[key]; ok {
			return v
		}
		return os.Getenv(key)
	}
	option := func(flag string) string {
		for i, arg := range def.Args {
			if arg == "--" {
				break
			}
			if arg == flag && i+1 < len(def.Args) {
				return def.Args[i+1]
			}
			if v, ok := strings.CutPrefix(arg, flag+"="); ok {
				return v
			}
		}
		return ""
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", false, err
	}
	expand := func(path string) (string, error) {
		if path == "~" {
			return home, nil
		}
		if strings.HasPrefix(filepath.ToSlash(path), "~/") {
			path = filepath.Join(home, path[2:])
		}
		return filepath.Abs(path)
	}
	agent := option("--agent-dir")
	if agent == "" {
		agent = env("PI_CODING_AGENT_DIR")
	}
	if agent == "" {
		agent = filepath.Join(home, ".pi", "agent")
	}
	agent, err = expand(agent)
	if err != nil {
		return "", false, err
	}
	custom := option("--session-dir")
	if custom == "" {
		custom = env("PI_CODING_AGENT_SESSION_DIR")
	}
	if custom == "" {
		f, err := os.Open(filepath.Join(agent, "settings.json"))
		if err == nil {
			defer f.Close()
			var settings struct{ SessionDir string }
			if err := json.NewDecoder(io.LimitReader(f, 2<<20)).Decode(&settings); err != nil {
				return "", false, err
			}
			custom = settings.SessionDir
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", false, err
		}
	}
	if custom != "" {
		root, err = expand(custom)
		return root, true, err
	}
	return filepath.Join(agent, "sessions"), false, nil
}

type piDirectoryEntry struct {
	modified time.Time
	size     int64
	session  nativeSession
}

func (r *piRuntime) Discover(ctx context.Context) ([]nativeSession, error) {
	root, flat, err := piSessionDirectory(r.host.def)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(root)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	next := make(map[string]piDirectoryEntry)
	var rows []nativeSession
	scan := func(dir string, entries []os.DirEntry) error {
		for _, e := range entries {
			if err := ctx.Err(); err != nil {
				return err
			}
			if !e.Type().IsRegular() || filepath.Ext(e.Name()) != ".jsonl" {
				continue
			}
			path := filepath.Join(dir, e.Name())
			info, err := e.Info()
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return err
			}
			entry, ok := r.directory[path]
			if !ok || !entry.modified.Equal(info.ModTime()) || entry.size != info.Size() {
				ss, err := piSessionSummary(ctx, path, info.ModTime())
				if errors.Is(err, os.ErrNotExist) {
					continue
				}
				if err != nil {
					return err
				}
				entry = piDirectoryEntry{modified: info.ModTime(), size: info.Size(), session: ss}
			}
			next[path] = entry
			if entry.session.ID != "" {
				rows = append(rows, entry.session)
			}
		}
		return nil
	}
	if flat {
		err = scan(root, entries)
	} else {
		for _, e := range entries {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if !e.IsDir() {
				continue
			}
			dir := filepath.Join(root, e.Name())
			files, err := os.ReadDir(dir)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return nil, err
			}
			if err := scan(dir, files); err != nil {
				return nil, err
			}
		}
	}
	if err != nil {
		return nil, err
	}
	r.directory = next
	return rows, nil
}

type piStoredMessage struct {
	ToolCallID, ToolName   string
	IsError                bool
	Details                json.RawMessage
	Role                   string
	Content                json.RawMessage
	Timestamp              int64
	StopReason             string
	Provider, ErrorMessage string
}

func (m piStoredMessage) text() string {
	var text string
	if json.Unmarshal(m.Content, &text) == nil {
		return text
	}
	var blocks []struct{ Type, Text string }
	_ = json.Unmarshal(m.Content, &blocks)
	var b strings.Builder
	for _, block := range blocks {
		if block.Type == "text" {
			b.WriteString(block.Text)
		}
	}
	return b.String()
}

func piSessionSummary(ctx context.Context, path string, modified time.Time) (nativeSession, error) {
	f, err := os.Open(path)
	if err != nil {
		return nativeSession{}, err
	}
	defer f.Close()
	reader := bufio.NewReaderSize(f, 64<<10)
	var ss nativeSession
	var name, first string
	for {
		if err := ctx.Err(); err != nil {
			return nativeSession{}, err
		}
		// Image and tool records can be huge. Keep directory reads bounded;
		// Pi itself loads the conversation on demand via --session.
		line, err := reader.ReadSlice('\n')
		var buf []byte
		for err == bufio.ErrBufferFull {
			if len(buf) < 1<<20 {
				buf = append(buf, line...)
			}
			if err := ctx.Err(); err != nil {
				return nativeSession{}, err
			}
			line, err = reader.ReadSlice('\n')
		}
		if err != nil && err != io.EOF {
			return nativeSession{}, err
		}
		if len(buf) > 0 {
			if len(buf) >= 1<<20 {
				line = nil
			} else {
				line = append(buf, line...)
			}
		}
		var row struct {
			Type, ID, CWD, Name, Timestamp string
			Message                        piStoredMessage
		}
		if len(line) > 0 && json.Unmarshal(line, &row) == nil {
			stamp, _ := time.Parse(time.RFC3339Nano, row.Timestamp)
			if ss.ID == "" {
				if row.Type != "session" || row.ID == "" || !filepath.IsAbs(row.CWD) {
					return nativeSession{}, nil
				}
				ss = nativeSession{ID: path, CWD: row.CWD, CreatedAt: modified.UnixMilli(), UpdatedAt: modified.UnixMilli()}
				if !stamp.IsZero() {
					ss.CreatedAt = stamp.UnixMilli()
				}
			} else if row.Type == "session_info" {
				name = strings.TrimSpace(row.Name)
			} else if row.Type == "message" && (row.Message.Role == "user" || row.Message.Role == "assistant") {
				if first == "" && row.Message.Role == "user" {
					text := []rune(strings.Join(strings.Fields(row.Message.text()), " "))
					first = string(text[:min(len(text), 60)])
				}
				if row.Message.Role == "user" || row.Message.StopReason == "stop" {
					activity := row.Message.Timestamp
					if activity == 0 && !stamp.IsZero() {
						activity = stamp.UnixMilli()
					}
					ss.RecencyAt = max(ss.RecencyAt, activity)
				}
			}
		}
		if err == io.EOF {
			break
		}
	}
	ss.Title = name
	if ss.Title == "" {
		ss.Title = first
	}
	if ss.Title == "" {
		ss.Title = "Pi 会话"
	}
	return ss, nil
}

// Pi can append startup metadata even when the caller only asks for history
// or models. Let Pi read its own format and branch state from a private copy.
func piPreviewFile(ctx context.Context, source string) (string, error) {
	in, err := os.Open(source)
	if err != nil {
		return "", err
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("Pi 会话文件不可读取")
	}
	out, err := os.CreateTemp("", "reignhub-pi-*.jsonl")
	if err != nil {
		return "", err
	}
	for remaining := info.Size(); remaining > 0 && err == nil; {
		err = ctx.Err()
		if err == nil {
			var n int64
			n, err = io.CopyN(out, in, min(remaining, 1<<20))
			remaining -= n
		}
	}
	err = errors.Join(err, out.Close())
	if err != nil {
		os.Remove(out.Name())
		return "", err
	}
	return out.Name(), nil
}
