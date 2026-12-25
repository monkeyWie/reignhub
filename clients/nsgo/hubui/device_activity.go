package hubui

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/nsgo-dev/nsgo/core"
)

type activityTurn struct{ session, turn string }
type deviceCardKey struct {
	activityTurn
	target string
}

type deviceLinkCard struct {
	key        deviceCardKey
	operations []Object
}

// A source owns its parent sessions. Operations arrive in creation order, so
// the first operation fixes each target's position throughout progress updates.
func (s *State) updateDeviceCards() {
	cards := make(map[activityTurn][]deviceLinkCard)
	index := make(map[deviceCardKey]int)
	for target, source := range s.activitySources {
		for _, op := range s.sessionOperations(target, source) {
			switch str(op, "kind") {
			case "push", "pull", "exec":
			default:
				continue
			}
			turn := activityTurn{sessionIdentity(s.linkedSession(op, true)), str(op, "parentTurn")}
			key := deviceCardKey{turn, str(op, "target")}
			if key.target == "" || turn.turn == "" || str(op, "id") == "" || str(op, "parentSession") == "" {
				continue
			}
			i, ok := index[key]
			if !ok {
				i = len(cards[turn])
				index[key] = i
				cards[turn] = append(cards[turn], deviceLinkCard{key: key})
			}
			c := &cards[turn][i]
			c.operations = append(c.operations, op)
		}
	}
	for key := range s.deviceCardOpen {
		if _, ok := index[key]; !ok {
			delete(s.deviceCardOpen, key)
		}
	}
	s.deviceCards = cards
}

func (s *State) operationDevice(cx *core.Scope, op Object) (string, string) {
	s.read()
	target := s.delegationTarget(op)
	if target == control.LocalTarget && s.api.CanHost() {
		return s.localDeviceName(cx), string(cx.Env().OS())
	}
	if d := s.networkDevice(target); d != nil {
		return deviceName(d), str(d, "platform")
	}
	// A phone may know the initiating desktop but not its paired destination.
	name := str(op, "deviceName")
	if name == "" {
		name = locales.For(cx).UnnamedDevice()
	}
	return name, str(op, "platform")
}

func operationTitle(l locales.Messages, op Object) string {
	switch str(op, "kind") {
	case "push":
		return l.Upload()
	case "pull":
		return l.DownloadAction()
	}
	return l.ActivityCommand()
}

func operationName(op Object) string {
	name := str(op, "name")
	if str(op, "kind") == "exec" {
		// A hidden argument list has no disclosure action.
		return strings.TrimSuffix(name, " …")
	}
	return name
}

func operationSummary(l locales.Messages, ops []Object) string {
	if len(ops) == 1 {
		op := ops[0]
		if str(op, "kind") == "exec" {
			return operationName(op)
		}
		out := operationTitle(l, op) + " " + str(op, "name")
		if op["size"] != nil || str(op, "state") == "completed" {
			out += " · " + formatFileSize(number(op, "size"))
		}
		return out
	}
	var pushes, pulls, commands int
	for _, op := range ops {
		switch str(op, "kind") {
		case "push":
			pushes++
		case "pull":
			pulls++
		case "exec":
			commands++
		}
	}
	var parts []string
	if pushes > 0 {
		parts = append(parts, l.LinkUploads(pushes))
	}
	if pulls > 0 {
		parts = append(parts, l.LinkDownloads(pulls))
	}
	if commands > 0 {
		parts = append(parts, l.LinkCommands(commands))
	}
	return strings.Join(parts, " · ")
}

func operationPercent(op Object) float32 {
	if size := number(op, "size"); size > 0 {
		return float32(min(100, max(0, 100*float64(number(op, "done"))/float64(size))))
	}
	return 0
}

// An unconfirmed write always needs attention, even when another operation
// succeeded. Show progress for the running transfers with known sizes.
func operationStatus(l locales.Messages, ops []Object) (string, string) {
	var last Object
	var running bool
	var done, size float64
	for _, op := range ops {
		last = op
		switch str(op, "state") {
		case "completed", "failed", "cancelled":
		case "running":
			running = true
			if n := number(op, "size"); n > 0 {
				size += float64(n)
				done += float64(number(op, "done"))
			}
		default:
			return "unconfirmed", l.LinkUnconfirmed()
		}
	}
	if running {
		if size > 0 {
			if done >= size {
				return "running", l.LinkVerifying()
			}
			return "running", strconv.Itoa(max(0, int(100*done/size))) + "%"
		}
		return "running", l.DelegateWorking()
	}
	// The list is in submission order. Keep older failures in the details.
	switch str(last, "state") {
	case "failed":
		if last["exitCode"] != nil {
			return "failed", l.LinkExit(strconv.FormatInt(number(last, "exitCode"), 10))
		}
		if str(last, "failure") == "offline" {
			return "failed", l.DeviceOffline()
		}
		return "failed", l.DelegateFailed()
	case "cancelled":
		return "cancelled", l.DelegateStopped()
	default:
		return "completed", l.DelegateComplete()
	}
}

func operationDetail(l locales.Messages, op Object) string {
	state, caption := operationStatus(l, []Object{op})
	var parts []string
	if str(op, "kind") == "exec" {
		if op["exitCode"] != nil {
			parts = append(parts, l.LinkExit(strconv.FormatInt(number(op, "exitCode"), 10)))
		}
		if ms := number(op, "finished") - number(op, "created"); ms >= 0 && number(op, "finished") > 0 {
			if ms < 1000 {
				parts = append(parts, l.LinkMillis(strconv.FormatInt(ms, 10)))
			} else {
				parts = append(parts, l.LinkDuration(fmt.Sprintf("%.1f", float64(ms)/1000)))
			}
		}
		if flag(op, "truncated") {
			parts = append(parts, l.LinkTruncated())
		}
	} else if size := number(op, "size"); size > 0 || state == "completed" {
		if state == "running" && size > 0 {
			parts = append(parts, formatFileSize(number(op, "done"))+" / "+formatFileSize(size))
		} else {
			parts = append(parts, formatFileSize(size))
		}
		if state == "completed" && len(str(op, "sha256")) == 64 {
			parts = append(parts, l.LinkVerified())
		}
	}
	switch state {
	case "unconfirmed":
		parts = append(parts, caption, l.LinkCheckDevice())
	case "failed":
		switch str(op, "failure") {
		case "denied":
			caption = l.LinkDenied()
		case "unsupported":
			caption = l.LinkUnsupported()
		case "offline":
			caption = l.DeviceOffline()
		case "destination":
			caption = l.LinkDestination()
		case "checksum":
			caption = l.LinkChecksumFailed()
		default:
			if op["exitCode"] != nil {
				return strings.Join(parts, " · ")
			}
			caption = choose(str(op, "kind") == "exec", l.LinkCommandFailed(), l.LinkTransferFailed())
		}
		parts = append(parts, caption)
	case "running", "cancelled":
		parts = append(parts, caption)
	}
	return strings.Join(parts, " · ")
}
