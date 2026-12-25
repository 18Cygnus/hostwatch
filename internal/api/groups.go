package api

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/18cygnus/hostwatch/internal/ids"
	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

var (
	tagName  = regexp.MustCompile(`^[a-z0-9-]{1,32}$`)
	tagColor = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)
)

type groupView struct {
	ID         string    `json:"id"`
	Name       string    `json:"name"`
	IsSystem   bool      `json:"is_system"`
	HostCount  int       `json:"host_count"`
	CheckCount int       `json:"check_count"`
	CreatedAt  time.Time `json:"created_at"`
}

func viewGroup(g storeconfig.Group) groupView {
	return groupView{g.ID, g.Name, g.System, g.Hosts, g.Checks, utc(g.CreatedAt)}
}

func groupByID(ctx context.Context, tx *sqlitex.Tx, id string) (storeconfig.Group, error) {
	groups, err := storeconfig.Groups(ctx, tx)
	if err != nil {
		return storeconfig.Group{}, err
	}
	if i := slices.IndexFunc(groups, func(g storeconfig.Group) bool { return g.ID == id }); i >= 0 {
		return groups[i], nil
	}
	return storeconfig.Group{}, storeconfig.ErrNotFound
}

func unknownGroup(err error) error {
	if err == storeconfig.ErrNotFound {
		return refuse(http.StatusUnprocessableEntity, "group_not_found")
	}
	return err
}

func freeGroupName(ctx context.Context, tx *sqlitex.Tx, name, except string) error {
	groups, err := storeconfig.Groups(ctx, tx)
	if err == nil && slices.ContainsFunc(groups, func(g storeconfig.Group) bool { return g.ID != except && strings.EqualFold(g.Name, name) }) {
		err = refusal{Status: http.StatusConflict, Code: "group_name_taken", Detail: "Another group has this name."}
	}
	return err
}

func groupInput(r *http.Request) (string, error) {
	var body notNull[struct {
		Name string `json:"name"`
	}]
	if err := decode(r, &body); err != nil {
		return "", err
	}
	name := body.value.Name
	var bad invalid
	bad.length("name", name, 60)
	bad.noNUL("name", name)
	return name, bad.err()
}

func (f *invalid) noNUL(field, value string) {
	f.require(!strings.ContainsRune(value, 0), field, "invalid_format", "Must not contain a NUL character.")
}

func (v inventory) listGroups(w http.ResponseWriter, r *http.Request) error {
	var groups []storeconfig.Group
	if err := v.read(r, func(tx *sqlitex.Tx) (err error) {
		groups, err = storeconfig.Groups(r.Context(), tx)
		return err
	}); err != nil {
		return err
	}
	order := map[string]string{}
	views := make([]groupView, len(groups))
	for i, g := range groups {
		views[i], order[g.ID] = viewGroup(g), fmt.Sprintf("%010d%s\x00%s", g.SortOrder, strings.ToLower(g.Name), g.ID)
	}
	out, err := paginate(r, views, func(g groupView) string { return order[g.ID] })
	if err != nil {
		return err
	}
	return respond(w, http.StatusOK, out)
}

func (v inventory) createGroup(w http.ResponseWriter, r *http.Request) error {
	name, err := groupInput(r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	var out groupView
	if err := v.write(ctx, func(tx *sqlitex.Tx, now time.Time) error {
		if err := freeGroupName(ctx, tx, name, ""); err != nil {
			return err
		}
		out = viewGroup(storeconfig.Group{ID: ids.New(ids.Group, now), Name: name, CreatedAt: now.Unix()})
		if err := storeconfig.InsertGroup(ctx, tx, out.ID, name, now.Unix()); err != nil {
			return err
		}
		return audited(tx, r, now, "group.create", "group", out.ID, map[string]any{"name": name})
	}); err != nil {
		return err
	}
	return respond(w, http.StatusCreated, out)
}

func changeableGroup(ctx context.Context, tx *sqlitex.Tx, id string) (storeconfig.Group, error) {
	g, err := groupByID(ctx, tx, id)
	if err == nil && g.System {
		err = refusal{Status: http.StatusConflict, Code: "system_group", Detail: "A built-in group cannot be renamed or deleted."}
	}
	return g, err
}

func (v inventory) renameGroup(w http.ResponseWriter, r *http.Request) error {
	name, err := groupInput(r)
	if err != nil {
		return err
	}
	ctx, id := r.Context(), r.PathValue("group_id")
	var out groupView
	if err := v.write(ctx, func(tx *sqlitex.Tx, now time.Time) error {
		g, err := changeableGroup(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := freeGroupName(ctx, tx, name, id); err != nil {
			return err
		}
		if err := storeconfig.RenameGroup(ctx, tx, id, name); err != nil {
			return err
		}
		previous := g.Name
		g.Name = name
		out = viewGroup(g)
		return audited(tx, r, now, "group.update", "group", id, map[string]any{"name": name, "previous_name": previous})
	}); err != nil {
		return err
	}
	return respond(w, http.StatusOK, out)
}

func (v inventory) deleteGroup(w http.ResponseWriter, r *http.Request) error {
	ctx, id := r.Context(), r.PathValue("group_id")
	var closed []storeconfig.IncidentRef
	if err := v.write(ctx, func(tx *sqlitex.Tx, now time.Time) error {
		g, err := changeableGroup(ctx, tx, id)
		if err != nil {
			return err
		}
		if g.Hosts > 0 || g.Checks > 0 {
			return refusal{Status: http.StatusConflict, Code: "group_not_empty", Detail: "Move its hosts and checks to another group first."}
		}
		if closed, err = closeRules(ctx, tx, r, id, "rule_disabled", "switched off", now); err != nil {
			return err
		}
		if err := storeconfig.DeleteGroup(ctx, tx, id); err != nil {
			return err
		}
		return audited(tx, r, now, "group.delete", "group", id, map[string]any{"name": g.Name})
	}); err != nil {
		return err
	}
	v.engine.Closed(ctx, closed)
	return noContent(w)
}

type tagView struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Color     *string   `json:"color"`
	HostCount int       `json:"host_count"`
	CreatedAt time.Time `json:"created_at"`
}

func viewTag(t storeconfig.Tag) tagView {
	return tagView{t.ID, t.Name, t.Color, t.Hosts, utc(t.CreatedAt)}
}

func (f *invalid) tagList(field string, tags []string) {
	unique := slices.Compact(slices.Sorted(slices.Values(tags)))
	f.require(len(tags) <= 20 && len(unique) == len(tags), field, "out_of_range", "Must be at most 20 different tags.")
}

func knownTags(ctx context.Context, tx *sqlitex.Tx, field string, wanted []string) (string, error) {
	tags, err := storeconfig.Tags(ctx, tx)
	if err != nil {
		return "", err
	}
	for _, id := range wanted {
		if !slices.ContainsFunc(tags, func(t storeconfig.Tag) bool { return t.ID == id }) {
			return "", invalid{{Field: field, Code: "invalid_format", Message: "No such tag."}}
		}
	}
	list, err := json.Marshal(wanted)
	return string(list), err
}

func (v inventory) listTags(w http.ResponseWriter, r *http.Request) error {
	var views []tagView
	if err := v.read(r, func(tx *sqlitex.Tx) error {
		tags, err := storeconfig.Tags(r.Context(), tx)
		for _, t := range tags {
			views = append(views, viewTag(t))
		}
		return err
	}); err != nil {
		return err
	}
	out, err := paginate(r, views, func(t tagView) string { return t.Name })
	if err != nil {
		return err
	}
	return respond(w, http.StatusOK, out)
}

func (v inventory) createTag(w http.ResponseWriter, r *http.Request) error {
	var body notNull[struct {
		Name  string  `json:"name"`
		Color *string `json:"color"`
	}]
	if err := decode(r, &body); err != nil {
		return err
	}
	name, color := body.value.Name, body.value.Color
	var bad invalid
	bad.require(tagName.MatchString(name), "name", "invalid_format", "Must be 1 to 32 characters of a-z, 0-9 or hyphen.")
	bad.require(color == nil || tagColor.MatchString(*color), "color", "invalid_format", "Must look like #1a2b3c.")
	if err := bad.err(); err != nil {
		return err
	}
	ctx := r.Context()
	var out tagView
	if err := v.write(ctx, func(tx *sqlitex.Tx, now time.Time) error {
		tag := storeconfig.Tag{ID: ids.New(ids.Tag, now), Name: name, Color: color, CreatedAt: now.Unix()}
		out = viewTag(tag)
		inserted, err := storeconfig.InsertTag(ctx, tx, tag)
		if err != nil {
			return err
		}
		if !inserted {
			return refusal{Status: http.StatusConflict, Code: "tag_name_taken", Detail: "Another tag has this name."}
		}
		return audited(tx, r, now, "tag.create", "tag", tag.ID, map[string]any{"name": name})
	}); err != nil {
		return err
	}
	return respond(w, http.StatusCreated, out)
}

func (v inventory) deleteTag(w http.ResponseWriter, r *http.Request) error {
	ctx, id := r.Context(), r.PathValue("tag_id")
	if err := v.write(ctx, func(tx *sqlitex.Tx, now time.Time) error {
		name, err := storeconfig.DeleteTag(ctx, tx, id)
		if err != nil {
			return err
		}
		return audited(tx, r, now, "tag.delete", "tag", id, map[string]any{"name": name})
	}); err != nil {
		return err
	}
	return noContent(w)
}
