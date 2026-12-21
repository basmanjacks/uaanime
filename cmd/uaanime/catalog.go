package main

import (
	"context"
	"strings"

	"github.com/basmanjacks/uaanime/internal/i18n"
	"github.com/basmanjacks/uaanime/internal/provider"
)

// catalogCard — стабільна форма картки `catalog --json`: усі ключі є завжди.
// HasDub і HasSub — null, коли сайт про озвучення й субтитри нічого не каже:
// карусель сезонного топу несе лише назву, і false там був би вигадкою.
type catalogCard struct {
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	Year          int      `json:"year"`
	EpisodesAired int      `json:"episodes_aired"`
	EpisodesTotal int      `json:"episodes_total"`
	Genres        []string `json:"genres"`
	Rating        float64  `json:"rating"`
	Studios       []string `json:"studios"`
	HasDub        *bool    `json:"has_dub"`
	HasSub        *bool    `json:"has_sub"`
}

// cmdCatalog — блоки каталогу домівки без TUI: той самий кеш і TTL, --fresh
// минає кеш. --dub лишає тайтли з озвученням і має сенс лише для fresh: для
// top-season відповіддю був би завжди порожній список, тож це помилка вжитку.
func (a *app) cmdCatalog(ctx context.Context, name string, opt options) int {
	kind := provider.CatalogKind(name)
	if kind != provider.CatalogTopSeason && kind != provider.CatalogFresh {
		return usageError(opt.json)
	}
	if opt.dub && kind != provider.CatalogFresh {
		fail(opt.json, i18n.CodeUsage, i18n.MsgCatalogDubOnlyFresh)
		return 2
	}
	eng := a.engineWithoutPlayer()
	var (
		cards   []provider.TitleCard
		offline bool
		err     error
	)
	if opt.fresh {
		cards, err = eng.CatalogFresh(ctx, kind)
	} else {
		cards, offline, err = eng.CatalogCached(ctx, kind)
	}
	if err != nil {
		a.printCommandError(err)
		return 1
	}
	if offline && !opt.json {
		errln(i18n.MsgOfflineCache)
	}
	out := make([]catalogCard, 0, len(cards))
	for _, c := range cards {
		if opt.dub && !c.HasDub {
			continue
		}
		card := catalogCard{
			ID: titleID(c.TitleRef), Name: c.Name, Year: c.Year,
			EpisodesAired: c.EpAired, EpisodesTotal: c.EpTotal,
			Genres: append([]string{}, c.Genres...), Rating: c.Rating,
			Studios: append([]string{}, c.Studios...),
		}
		if c.HasDub || c.HasSub {
			card.HasDub, card.HasSub = &c.HasDub, &c.HasSub
		}
		out = append(out, card)
	}
	if opt.json {
		return printJSON(out)
	}
	if len(out) == 0 {
		outln(i18n.MsgNothingFound)
		return 0
	}
	for i, c := range out {
		outf("%s\t%s\t%s\t%s\t%s\n", c.ID, c.Name, cardYear(provider.TitleCard{Year: c.Year}),
			i18n.EpisodesOf(c.EpisodesAired, c.EpisodesTotal), strings.Join(out[i].Studios, ", "))
	}
	return 0
}
