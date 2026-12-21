package main

import (
	"context"
	"fmt"
	"strings"

	"github.com/basmanjacks/uaanime/internal/errs"
	"github.com/basmanjacks/uaanime/internal/i18n"
	"github.com/basmanjacks/uaanime/internal/provider"
)

const (
	infoOngoing   = "ongoing"
	infoCompleted = "completed"
)

// infoTitle — стабільна форма виводу `info --json` з усіма полями.
type infoTitle struct {
	ID            string       `json:"id"`
	Name          string       `json:"name"`
	OriginalName  string       `json:"original_name"`
	Year          int          `json:"year"`
	Status        string       `json:"status"`
	EpisodesAired int          `json:"episodes_aired"`
	EpisodesTotal int          `json:"episodes_total"`
	Genres        []string     `json:"genres"`
	Rating        float64      `json:"rating"`
	Votes         int          `json:"votes"`
	OtherSeasons  []infoSeason `json:"other_seasons"`
	// NextSeason — що дивитися після цього тайтлу; null — це останній або сайт
	// порядку не дає.
	NextSeason *infoSeason `json:"next_season"`
	Poster     string      `json:"poster"`
}

type infoSeason struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func (a *app) cmdInfo(ctx context.Context, id string) int {
	ref, ok := a.refFromID(id)
	if !ok {
		return 2
	}
	informer, ok := a.provider.(provider.Informer)
	if !ok {
		a.printCommandError(fmt.Errorf(i18n.MsgInfoUnsupported, a.provider.Name(), errs.ErrProvider))
		return 1
	}
	info, err := informer.Info(ctx, ref)
	if err != nil {
		a.printCommandError(err)
		return 1
	}

	title := infoTitle{
		ID:            titleID(ref),
		Name:          info.Name,
		OriginalName:  info.OriginalName,
		Year:          info.Year,
		Status:        infoStatus(info.EpAired, info.EpTotal),
		EpisodesAired: info.EpAired,
		EpisodesTotal: info.EpTotal,
		Genres:        append([]string{}, info.Genres...),
		Rating:        info.Rating,
		Votes:         info.Votes,
		OtherSeasons:  make([]infoSeason, len(info.Related)),
		Poster:        info.Poster,
	}
	for i, related := range info.Related {
		title.OtherSeasons[i] = infoSeason{ID: titleID(related), Name: related.Name}
	}
	if info.Next != nil {
		title.NextSeason = &infoSeason{ID: titleID(*info.Next), Name: info.Next.Name}
	}
	if a.json {
		return printJSON(title)
	}
	title.printText()
	return 0
}

func infoStatus(aired, total int) string {
	switch {
	case aired > 0 && total > 0 && aired >= total:
		return infoCompleted
	case aired > 0 && (total == 0 || aired < total):
		return infoOngoing
	default:
		return ""
	}
}

func (t infoTitle) printText() {
	if t.Name != "" {
		outf(i18n.MsgInfoName+"\n", t.Name)
	}
	if t.OriginalName != "" {
		outf(i18n.MsgInfoOriginalName+"\n", t.OriginalName)
	}
	if t.Year > 0 {
		outf(i18n.MsgInfoYear+"\n", t.Year)
	}
	switch t.Status {
	case infoOngoing:
		outf(i18n.MsgInfoStatus+"\n", i18n.MsgInfoOngoing)
	case infoCompleted:
		outf(i18n.MsgInfoStatus+"\n", i18n.MsgInfoCompleted)
	}
	if t.EpisodesTotal > 0 {
		outf(i18n.MsgInfoEpisodes+"\n", t.EpisodesAired, t.EpisodesTotal)
	} else if t.EpisodesAired > 0 {
		outf(i18n.MsgInfoEpisodesUnknown+"\n", t.EpisodesAired)
	}
	if len(t.Genres) > 0 {
		outf(i18n.MsgInfoGenres+"\n", strings.Join(t.Genres, ", "))
	}
	if t.Rating > 0 {
		outf(i18n.MsgInfoRating+"\n", t.Rating, t.Votes)
	}
	for _, season := range t.OtherSeasons {
		outf("%s\t%s\n", season.ID, season.Name)
	}
	if t.NextSeason != nil {
		outf(i18n.MsgInfoNext+"\n", t.NextSeason.ID, t.NextSeason.Name)
	}
	if t.Poster != "" {
		outf(i18n.MsgInfoPoster+"\n", t.Poster)
	}
}
