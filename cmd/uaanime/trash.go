package main

import (
	"strings"
	"time"

	"github.com/basmanjacks/uaanime/internal/download"
	"github.com/basmanjacks/uaanime/internal/i18n"
	"github.com/basmanjacks/uaanime/internal/provider"
)

// maxReplacedLimit — стеля --replaced-limit у ГіБ (1 ПіБ): далі множення на
// 2^30 наближалося б до межі int64.
const maxReplacedLimit = 1 << 20

// trashedFile — відео в кошику чи прибране туди щойно. path — де файл лежав і
// куди його поверне restore.
type trashedFile struct {
	Path    string        `json:"path"`
	Episode int           `json:"episode"`
	Studio  string        `json:"studio"`
	Kind    provider.Kind `json:"kind"`
	Height  int           `json:"height"`
	Bytes   int64         `json:"bytes"`
}

func trashedFiles(files []download.TrashedFile) []trashedFile {
	out := make([]trashedFile, 0, len(files))
	for _, f := range files {
		out = append(out, trashedFile(f))
	}
	return out
}

// trashItem — запис у `trash list|restore|purge --json`. Пошкоджений запис має
// лише trash_id і error.
type trashItem struct {
	TrashID string         `json:"trash_id"`
	ID      string         `json:"id,omitempty"`
	Name    string         `json:"name,omitempty"`
	Reason  string         `json:"reason,omitempty"`
	Created string         `json:"created,omitempty"`
	Expires string         `json:"expires,omitempty"`
	Bytes   int64          `json:"bytes"`
	Files   []trashedFile  `json:"files"`
	Error   *jsonErrorBody `json:"error,omitempty"`
}

func (a *app) trashItems(items []download.TrashItem) []trashItem {
	out := make([]trashItem, 0, len(items))
	for _, it := range items {
		row := trashItem{TrashID: it.ID, Bytes: it.Bytes, Files: trashedFiles(it.Files)}
		if it.Err != nil {
			body := errorBody(it.Err, a.debug)
			row.Error = &body
		} else {
			row.ID, row.Name, row.Reason = titleID(it.Ref), it.Ref.Name, string(it.Reason)
			row.Created = it.Created.UTC().Format(time.RFC3339)
			row.Expires = it.Created.Add(download.TrashTTL).UTC().Format(time.RFC3339)
		}
		out = append(out, row)
	}
	return out
}

// removeResult — вивід `remove --json`.
type removeResult struct {
	ID      string        `json:"id"`
	TrashID string        `json:"trash_id"`
	Removed []trashedFile `json:"removed"`
	// Kept — файли цих серій, яких uaanime не створював і тому не чіпає.
	Kept   []string `json:"kept"`
	DryRun bool     `json:"dry_run"`
}

// cmdRemove — збережені серії в кошик, однією операцією на весь діапазон.
func (a *app) cmdRemove(id, episodes string, opt options) int {
	ref, ok := a.refFromID(id)
	if !ok {
		return 2
	}
	first, last, ok := parseEpisodeRange(episodes, a.json)
	if !ok {
		return 2
	}
	dir, ok := a.targetDir(opt, a.provider.IsFilm(ref))
	if !ok {
		return usageError(a.json)
	}
	res, err := download.Remove(dir, ref, first, last, opt.dryRun, time.Now())
	if err != nil {
		a.printCommandError(err)
		return 1
	}
	if a.json {
		return printJSON(removeResult{ID: titleID(ref), TrashID: res.TrashID, Removed: trashedFiles(res.Removed), Kept: append([]string{}, res.Kept...), DryRun: opt.dryRun})
	}
	text := i18n.MsgRemoved
	if opt.dryRun {
		text = i18n.MsgWouldRemove
	}
	for _, f := range res.Removed {
		outf(text+"\n", f.Path)
	}
	for _, path := range res.Kept {
		outf(i18n.MsgRemoveKept+"\n", path)
	}
	if !opt.dryRun {
		id := res.TrashID
		if opt.dir == "" && a.provider.IsFilm(ref) {
			id += " --films" // кошик фільмів — у їхній папці
		}
		outf(i18n.MsgRemovedID+"\n", id)
	}
	return 0
}

// cmdTrash — `trash list | restore <id> | purge [<id>|--expired]`.
func (a *app) cmdTrash(args []string, opt options) int {
	dir, ok := a.targetDir(opt, opt.films)
	if !ok {
		return usageError(a.json)
	}
	purgeOnly := opt.expired || opt.replacedLimit >= 0
	switch {
	case args[0] == "list" && len(args) == 1 && !purgeOnly && !opt.dryRun:
		return a.trashList(dir)
	case args[0] == "restore" && len(args) == 2 && !purgeOnly:
		return a.trashRestore(dir, args[1], opt.dryRun)
	case args[0] == "purge" && len(args) == 2 && !purgeOnly:
		return a.trashPurge(dir, download.PurgeOptions{ID: args[1], DryRun: opt.dryRun})
	case args[0] == "purge" && len(args) == 1 && (opt.expired || !purgeOnly):
		limit := int64(download.DefaultReplacedLimit)
		if opt.replacedLimit >= 0 {
			limit = int64(opt.replacedLimit) << 30
		}
		return a.trashPurge(dir, download.PurgeOptions{Expired: opt.expired, ReplacedLimit: limit, DryRun: opt.dryRun, Now: time.Now()})
	}
	return usageError(a.json)
}

func (a *app) trashList(dir string) int {
	items := download.ListTrash(dir)
	if a.json {
		return printJSON(a.trashItems(items))
	}
	if len(items) == 0 {
		outln(i18n.MsgTrashEmpty)
		return 0
	}
	for _, it := range items {
		if it.Err != nil {
			outf(i18n.MsgTrashDamagedRow+"\n", it.ID)
			continue
		}
		name := it.Ref.Name
		if name == "" {
			name = it.Ref.Slug
		}
		outf("%s\t%s\t%s\t%s\t%s\n", it.ID, name, a.trashedEpisodes(it), i18n.Bytes(it.Bytes),
			it.Created.Add(download.TrashTTL).Local().Format("2006-01-02 15:04"))
	}
	return 0
}

func (a *app) trashedEpisodes(it download.TrashItem) string {
	if a.provider.IsFilm(it.Ref) {
		return i18n.TuiFilm
	}
	nums := make([]int, 0, len(it.Files))
	for _, f := range it.Files {
		nums = append(nums, f.Episode)
	}
	return i18n.EpisodeList(nums)
}

func (a *app) trashRestore(dir, id string, dryRun bool) int {
	item, err := download.RestoreTrash(dir, id, dryRun)
	if err != nil {
		a.printCommandError(err)
		return 1
	}
	if a.json {
		return printJSON(struct {
			TrashID  string        `json:"trash_id"`
			ID       string        `json:"id"`
			Restored []trashedFile `json:"restored"`
			DryRun   bool          `json:"dry_run"`
		}{item.ID, titleID(item.Ref), trashedFiles(item.Files), dryRun})
	}
	text := i18n.MsgRestored
	if dryRun {
		text = i18n.MsgWouldRestore
	}
	for _, f := range item.Files {
		outf(text+"\n", f.Path)
	}
	return 0
}

// trashPurge видаляє назавжди. Код 1 — коли якийсь запис довелося пропустити.
func (a *app) trashPurge(dir string, o download.PurgeOptions) int {
	res, err := download.PurgeTrash(dir, o)
	if err != nil {
		a.printCommandError(err)
		return 1
	}
	code := 0
	if len(res.Skipped) > 0 {
		code = 1
	}
	var total int64
	for _, it := range res.Purged {
		total += it.Bytes
	}
	if a.json {
		return max(code, printJSON(struct {
			Purged  []trashItem `json:"purged"`
			Skipped []trashItem `json:"skipped"`
			Bytes   int64       `json:"bytes"`
			DryRun  bool        `json:"dry_run"`
		}{a.trashItems(res.Purged), a.trashItems(res.Skipped), total, o.DryRun}))
	}
	text := i18n.MsgPurged
	if o.DryRun {
		text = i18n.MsgWouldPurge
	}
	for _, it := range res.Purged {
		outf(text+"\n", strings.TrimSpace(it.ID+" "+it.Ref.Name), i18n.Bytes(it.Bytes))
	}
	for _, it := range res.Skipped {
		errf(i18n.MsgPurgeSkipped+"\n", it.ID, i18n.ErrorTextWithDebug(it.Err, a.debug))
	}
	if len(res.Purged)+len(res.Skipped) == 0 {
		outln(i18n.MsgPurgeNothing)
	}
	return code
}
