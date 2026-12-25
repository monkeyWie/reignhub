// Package swarm stores Agent profiles on the desktop that issues child tasks.
package swarm

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"
)

type Profile struct {
	ID         string `json:"id,omitempty"`
	Revision   string `json:"revision,omitempty"`
	Name       string `json:"name"`
	Device     string `json:"device"`
	DeviceName string `json:"deviceName,omitempty"`
	Agent      string `json:"agent"`
	AgentName  string `json:"agentName,omitempty"`
	Model      string `json:"model,omitempty"`
	ModelName  string `json:"modelName,omitempty"`
	Effort     string `json:"effort,omitempty"`
	Role       string `json:"role,omitempty"`
	Offline    bool   `json:"offline,omitempty"`
}

func (p Profile) Ref() string { return p.ID + "." + p.Revision }

func token() string {
	var b [16]byte
	rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func ValidRef(ref string) bool {
	if len(ref) != 65 || ref[32] != '.' {
		return false
	}
	for i, c := range ref {
		if i != 32 && !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

var (
	ErrStale    = errors.New("profile changed or removed, select it again")
	ErrConflict = errors.New("profile name already exists")
	ErrInvalid  = errors.New("invalid Agent profile")
)

func field(s string, size int) bool {
	return len(s) <= size && utf8.ValidString(s) && strings.IndexFunc(s, unicode.IsControl) < 0
}

// Save checks the previous revision on edits. Even a change to only the role
// must invalidate selections held in drafts and prompts on other controllers.
func Save(ctx context.Context, db *sql.DB, p Profile) (Profile, error) {
	p.Name = strings.TrimSpace(p.Name)
	p.Role = strings.TrimSpace(p.Role)
	p.Offline = false
	create := p.ID == "" && p.Revision == ""
	if (!create && !ValidRef(p.Ref())) || p.Name == "" || !field(p.Name, 512) || utf8.RuneCountInString(p.Name) > 80 ||
		strings.TrimSpace(p.Device) == "" || !field(p.Device, 1024) || !field(p.DeviceName, 512) ||
		strings.TrimSpace(p.Agent) == "" || !field(p.Agent, 256) || !field(p.AgentName, 512) ||
		!field(p.Model, 4096) || !field(p.ModelName, 512) || !field(p.Effort, 128) ||
		len(p.Role) > 16<<10 || !utf8.ValidString(p.Role) || strings.ContainsRune(p.Role, 0) {
		return Profile{}, ErrInvalid
	}
	if create {
		p.ID = token()
	}
	previous := p.Revision
	p.Revision = token()
	key := strings.ToLower(strings.Join(strings.Fields(p.Name), " "))
	data, err := json.Marshal(p)
	if err != nil {
		return Profile{}, err
	}
	var res sql.Result
	if create {
		res, err = db.ExecContext(ctx, `INSERT INTO swarm_profiles(id,revision,env,name_key,definition)
			SELECT ?,?,?,?,? WHERE (SELECT count(*) FROM swarm_profiles)<256
			ON CONFLICT(name_key) DO NOTHING`, p.ID, p.Revision, p.Device, key, data)
	} else {
		res, err = db.ExecContext(ctx, `UPDATE swarm_profiles SET revision=?,env=?,name_key=?,definition=?
			WHERE id=? AND revision=? AND NOT EXISTS(SELECT 1 FROM swarm_profiles WHERE name_key=? AND id<>?)`, p.Revision, p.Device, key, data, p.ID, previous, key, p.ID)
	}
	if err != nil {
		return Profile{}, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return Profile{}, err
	}
	if n == 0 {
		var conflict bool
		if err := db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM swarm_profiles WHERE name_key=? AND id<>?)", key, p.ID).Scan(&conflict); err != nil {
			return Profile{}, err
		}
		if conflict {
			return Profile{}, ErrConflict
		}
		if create {
			return Profile{}, errors.New("Agent profile limit reached (256)")
		}
		return Profile{}, ErrStale
	}
	return p, nil
}

func List(ctx context.Context, db *sql.DB) ([]Profile, error) {
	rows, err := db.QueryContext(ctx, "SELECT definition FROM swarm_profiles ORDER BY name_key")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Profile{}
	for rows.Next() {
		var data []byte
		if err := rows.Scan(&data); err != nil {
			return nil, err
		}
		var p Profile
		if err := json.Unmarshal(data, &p); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func Resolve(ctx context.Context, db *sql.DB, ref string) (Profile, error) {
	if !ValidRef(ref) {
		return Profile{}, ErrInvalid
	}
	var data []byte
	err := db.QueryRowContext(ctx, "SELECT definition FROM swarm_profiles WHERE id=? AND revision=?", ref[:32], ref[33:]).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return Profile{}, ErrStale
	}
	if err != nil {
		return Profile{}, err
	}
	var p Profile
	if err = json.Unmarshal(data, &p); err != nil {
		return Profile{}, err
	}
	return p, nil
}

func Delete(ctx context.Context, db *sql.DB, ref string) error {
	if !ValidRef(ref) {
		return ErrInvalid
	}
	res, err := db.ExecContext(ctx, "DELETE FROM swarm_profiles WHERE id=? AND revision=?", ref[:32], ref[33:])
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err == nil && n == 0 {
		return ErrStale
	}
	return err
}
