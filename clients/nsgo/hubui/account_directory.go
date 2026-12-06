package hubui

import (
	"reflect"
	"sort"
)

// The account directory and the transport snapshot have independent lifetimes.
// An offline account host has a sidebar row before its first successful handshake.
func (s *State) applyAccountDirectory(origin string, directory []Object) {
	sort.Slice(directory, func(i, j int) bool { return str(directory[i], "id") < str(directory[j], "id") })
	if origin == s.accountOrigin && reflect.DeepEqual(s.accountDevices, directory) {
		return
	}
	s.accountOrigin, s.accountDevices = origin, directory
	before := s.devices
	s.mergeDevices()
	visible := map[string]bool{}
	for _, d := range s.devices {
		visible[str(d, "id")] = true
	}
	for _, d := range before {
		if id := str(d, "id"); !visible[id] {
			s.forgetRoutes(id, "", "")
			s.cancelDeviceAttempt(id, "设备已从账号目录中移除")
			if s.target == id {
				s.selectDevice("")
			}
		}
	}
	s.reconcileEnvironments()
	s.autoReconnect()
}

func (s *State) mergeDevices() {
	saved := make(map[string]Object, len(s.savedDevices))
	members := make(map[string]bool, len(s.accountDevices))
	for _, d := range s.accountDevices {
		members[str(d, "id")] = true
	}
	var rows []Object
	for _, d := range s.savedDevices {
		id := str(d, "id")
		saved[id] = d
		if flag(d, "accountLinked") {
			origin := str(d, "service")
			_, signedOut := s.cx.Storage().GetItem("account-signed-out:" + origin)
			if signedOut || origin != "" && origin == s.accountOrigin {
				continue
			}
		}
		if members[id] {
			continue
		}
		rows = append(rows, d)
	}
	for _, entry := range s.accountDevices {
		id := str(entry, "id")
		d := copyObject(saved[id])
		for k, v := range entry {
			d[k] = v
		}
		d["accountMember"] = true
		rows = append(rows, d)
	}
	s.devices = rows
}
