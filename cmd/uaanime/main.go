// uaanime — термінальний перегляд аніме українською.
//
// Phase 1: headless-команди (search/episodes/resolve/play). TUI — Phase 3.
// UAANIME_FIXTURES=1 підміняє мережу файлами testdata/ (запуск з кореня репозиторію).
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"runtime"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/basmanjacks/uaanime/internal/download"
	"github.com/basmanjacks/uaanime/internal/errs"
	"github.com/basmanjacks/uaanime/internal/extractor"
	"github.com/basmanjacks/uaanime/internal/extractor/ashdi"
	"github.com/basmanjacks/uaanime/internal/extractor/hdvbua"
	"github.com/basmanjacks/uaanime/internal/extractor/moonanime"
	"github.com/basmanjacks/uaanime/internal/extractor/tortuga"
	"github.com/basmanjacks/uaanime/internal/httpx"
	"github.com/basmanjacks/uaanime/internal/i18n"
	"github.com/basmanjacks/uaanime/internal/library"
	"github.com/basmanjacks/uaanime/internal/playback"
	"github.com/basmanjacks/uaanime/internal/player"
	"github.com/basmanjacks/uaanime/internal/provider"
	"github.com/basmanjacks/uaanime/internal/provider/anitube"
	"github.com/basmanjacks/uaanime/internal/provider/eneyida"
	"github.com/basmanjacks/uaanime/internal/provider/kinotron"
	"github.com/basmanjacks/uaanime/internal/provider/kinovezha"
	"github.com/basmanjacks/uaanime/internal/provider/uaserial"
	"github.com/basmanjacks/uaanime/internal/store"
	"github.com/basmanjacks/uaanime/internal/ui"
)

func main() {
	os.Exit(run(os.Args[1:]))
}

// stdout/stderr — єдині виходи headless-команд. Змінні, а не os.Stdout напряму,
// щоб табличні тести run() читали вивід без підміни файлових дескрипторів.
// Перевірка «це термінал?» у runTUI лишається на справжньому os.Stdout.
var (
	stdout io.Writer = os.Stdout
	stderr io.Writer = os.Stderr
)

// Помилку запису у власний термінал перевіряти нема сенсу: повідомити про неї
// теж нікуди. Обгортки роблять це рішення явним один раз замість `_, _ =`
// біля кожного з сорока викликів.
func outf(format string, a ...any) { _, _ = fmt.Fprintf(stdout, format, a...) }
func outln(a ...any)               { _, _ = fmt.Fprintln(stdout, a...) }
func errf(format string, a ...any) { _, _ = fmt.Fprintf(stderr, format, a...) }
func errln(a ...any)               { _, _ = fmt.Fprintln(stderr, a...) }

// jsonError — форма помилки під --json: рівно один рядок на stderr.
type jsonError struct {
	Error jsonErrorBody `json:"error"`
}

type jsonErrorBody struct {
	Code       string `json:"code"`
	Message    string `json:"message"`
	Reason     string `json:"reason"`
	Retryable  bool   `json:"retryable"`
	RetryAfter int    `json:"retry_after,omitempty"`
}

// fail друкує помилку команди без значення error (вжиток, якість,
// скасування): причина невідома, повтор не допоможе. failErr — те саме для
// помилки з класом: код, текст, причина й retryable з однієї таблиці i18n.
func fail(jsonOut bool, code, text string) {
	writeError(jsonOut, jsonErrorBody{Code: code, Message: text, Reason: string(errs.ReasonUnknown)})
}

func failErr(jsonOut, debug bool, err error) {
	writeError(jsonOut, errorBody(err, debug))
}

// commandError — помилка команди з кодом і текстом, які ставить сам CLI
// (немає якості, скасування), але яку треба повернути значенням: діапазон
// download друкує її рядком серії, а не одразу на stderr. errorBody віддає її
// рівно так, як fail: причина невідома, без повтору і без --debug-хвоста.
// err — сентинел для errors.Is (може бути nil).
type commandError struct {
	code, text string
	err        error
}

func (e *commandError) Error() string { return e.text }
func (e *commandError) Unwrap() error { return e.err }

func errorBody(err error, debug bool) jsonErrorBody {
	var ce *commandError
	if errors.As(err, &ce) {
		return jsonErrorBody{Code: ce.code, Message: ce.text, Reason: string(errs.ReasonUnknown)}
	}
	reason, delay := errs.ReasonOf(err)
	body := jsonErrorBody{
		Code:      i18n.ErrorCode(err),
		Message:   i18n.ErrorTextWithDebug(err, debug),
		Reason:    string(reason),
		Retryable: i18n.ErrorRetryable(err),
	}
	if delay > 0 {
		body.RetryAfter = 1 + int((delay-1)/time.Second)
	}
	return body
}

// writeError друкує на stderr текст або один JSON-рядок із тим самим текстом.
// Код виходу вирішує викликач.
func writeError(jsonOut bool, body jsonErrorBody) {
	if !jsonOut {
		errln(body.Message)
		return
	}
	enc := json.NewEncoder(stderr)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(jsonError{Error: body}); err != nil {
		errln(body.Message)
	}
}

type app struct {
	provider   provider.Set
	extractors []extractor.Extractor
	store      *store.Store
	lib        *library.Library
	cfg        *store.Config
	dataDir    string
	writer     io.Closer
	debug      bool
	// json — команду запущено з --json: помилки друкуються JSON-рядком.
	json bool
	// rt — транспорт, на якому зібрано застосунок (nil = мережа). Тримаємо
	// його, бо завантажувач будує власний http.Client із власною політикою
	// редиректів і не може перевикористати httpx.NewClient — а фікстури й
	// наскрізні тести мусять діяти й на ньому.
	rt http.RoundTripper
}

func (a *app) Close() {
	if a.writer != nil {
		_ = a.writer.Close()
		a.writer = nil
	}
}

func newApp(readOnly bool) (*app, error) { return newAppWith(newTransport(), readOnly) }

// newTransport — шов для тестів: наскрізні сценарії підставляють фікстури
// з інжекцією збоїв мережі. У продакшні — мережа або фікстури за env.
var newTransport = defaultTransport

func defaultTransport() http.RoundTripper {
	if os.Getenv("UAANIME_FIXTURES") == "1" {
		return fixtureTransport()
	}
	return nil
}

// fixtureTransport — усі фікстурні транспорти разом; шляхи відносні до кореня
// репозиторію. Окремою функцією, щоб наскрізні тести могли обгорнути його
// інжекцією збоїв мережі.
func fixtureTransport() httpx.MultiTransport {
	return httpx.MultiTransport{
		anitube.FixtureTransport("internal/provider/anitube/testdata"),
		kinovezha.FixtureTransport("internal/provider/kinovezha/testdata"),
		eneyida.FixtureTransport("internal/provider/eneyida/testdata"),
		kinotron.FixtureTransport("internal/provider/kinotron/testdata"),
		uaserial.FixtureTransport("internal/provider/uaserial/testdata"),
		hdvbua.FixtureTransport("internal/extractor/hdvbua/testdata"),
		ashdi.FixtureTransport("internal/extractor/ashdi/testdata"),
		tortuga.FixtureTransport("internal/extractor/tortuga/testdata"),
		moonanime.FixtureTransport("internal/extractor/moonanime/testdata"),
	}
}

// filmSites — сайти фільмів за важливістю: перші швидші й точніше називають фільм.
func filmSites(client *http.Client) *provider.Films {
	return provider.NewFilms(kinovezha.New(client), eneyida.New(client), kinotron.New(client), uaserial.New(client))
}

// detectPlayer і journalInterval — шви для тестів: наскрізні сценарії
// підставляють фейковий плеєр і короткий крок журналу, проходячи справжній
// шлях Begin → Run → Finish. journalInterval 0 = дефолт рушія (5 с).
var (
	detectPlayer    = player.Detect
	journalInterval time.Duration
	// newLive — той самий шов для вікна в сесію: наскрізний сценарій має
	// дотягнутися до Live рівно так, як це робить пульт зі своєї горутини.
	newLive = func() *playback.Live { return &playback.Live{} }
	// mediaProbe — додаткова перевірка файла перед заміною (ffprobe, якщо є).
	mediaProbe = download.FFProbe
)

// newAppWith збирає застосунок поверх заданого транспорту (nil — мережа).
// Readers never recover an active journal. Writers acquire their process lease
// before loading state, otherwise even atomic saves could overwrite a newer
// library with a stale in-memory snapshot.
func newAppWith(rt http.RoundTripper, readOnly bool) (*app, error) {
	client := httpx.NewClient(rt)

	dir, err := store.DataDir()
	if err != nil {
		return nil, err
	}
	var writer io.Closer
	st := store.OpenReadOnly(dir)
	if !readOnly {
		writer, err = store.LockWriter(dir)
		if err != nil {
			return nil, err
		}
		defer func() {
			if writer != nil {
				_ = writer.Close()
			}
		}()
		st, err = store.Open(dir)
		if err != nil {
			return nil, err
		}
	}
	lib, err := st.LoadLibrary()
	if err != nil {
		return nil, err
	}
	cfg, err := st.LoadConfig()
	if err != nil {
		return nil, err
	}
	// вцілілий після збою журнал зливається на старті
	if !readOnly {
		if _, err := st.RecoverJournal(lib); err != nil {
			return nil, err
		}
	}
	a := &app{
		provider:   provider.Set{Anime: anitube.New(client), Films: filmSites(client)},
		extractors: []extractor.Extractor{ashdi.New(client), hdvbua.New(client), tortuga.New(client), moonanime.New(client)},
		store:      st,
		lib:        lib,
		cfg:        cfg,
		dataDir:    dir,
		writer:     writer,
		rt:         rt,
	}
	writer = nil // ownership passes to app until session finalization is done
	return a, nil
}

// options — прапорці, спільні для всіх команд; кожна бере лише ті, що розуміє.
type options struct {
	json   bool
	dryRun bool
	debug  bool
	// quality — бажана висота кадру для download; 0 означає «найкраща».
	quality int
	// dir — папка призначення для download; порожнє = з налаштувань.
	dir string
	// films — search, downloads і trash: про фільми, а не про аніме.
	films bool
	// fresh — episodes і catalog в обхід кешу метаданих.
	fresh bool
	// dub — catalog: лише тайтли з озвученням.
	dub bool
	// version — --version: надрукувати версію замість будь-якої команди.
	version bool
	// release — явний вибір релізу для download і resolve (--studio, --kind).
	release playback.ReleaseFilter
	// layout — розкладка папок для download (--layout); порожня — типова.
	layout download.Layout
	// keepGoing — діапазон download не зупиняється на серії, що не вдалася.
	keepGoing bool
	// progress — download пише JSON-рядки прогресу на stderr.
	progress bool
	// stallTimeout — --stall-timeout для download; без прапорця (stallSet
	// false) діє downloadStallTimeout, явний 0 — вимкнено.
	stallTimeout time.Duration
	stallSet     bool
	// replace — download: старі файли серії йдуть у кошик.
	replace bool
	// expired і replacedLimit (ГіБ; -1 — прапорця не було) — trash purge.
	expired       bool
	replacedLimit int
	// used — імена всіх заданих прапорців. Команди, що переносять чи видаляють
	// файли, відмовляють на незнайомому: проігнорований --dry-run став би
	// справжньою дією.
	used []string
}

// command — одна headless-команда. args завжди починається з імені команди,
// тому індекси збігаються з тим, що набрав користувач.
// maxArgs == 0 означає «без верхньої межі» (search склеює решту в запит).
type command struct {
	minArgs int
	maxArgs int
	run     func(a *app, ctx context.Context, args []string, opt options) int
	// readOnly — команду можна запускати під час відтворення (див. newAppWith).
	readOnly bool
	// flags — прапорці, які команда розуміє (крім --json і --debug); nil — не
	// перевіряти, як у старих команд.
	flags []string
}

// Таблиця — єдине джерело правди про арність команд: раніше вона жила
// одночасно в мапі minArgs і в повторних перевірках len(positional) у switch.
var commands = map[string]command{
	"doctor": {readOnly: true, minArgs: 1, maxArgs: 1, run: func(a *app, ctx context.Context, _ []string, opt options) int {
		return a.cmdDoctor(ctx, opt.json)
	}},
	"export": {readOnly: true, minArgs: 1, maxArgs: 1, run: func(a *app, _ context.Context, _ []string, _ options) int {
		if err := a.store.Export(stdout); err != nil {
			a.printCommandError(err)
			return 1
		}
		return 0
	}},
	"import": {minArgs: 2, maxArgs: 2, run: func(a *app, _ context.Context, args []string, _ options) int {
		return a.cmdImport(args[1])
	}},
	"search": {readOnly: true, minArgs: 2, run: func(a *app, ctx context.Context, args []string, opt options) int {
		return a.cmdSearch(ctx, strings.Join(args[1:], " "), opt)
	}},
	"info": {readOnly: true, minArgs: 2, maxArgs: 2, run: func(a *app, ctx context.Context, args []string, _ options) int {
		return a.cmdInfo(ctx, args[1])
	}},
	"episodes": {readOnly: true, minArgs: 2, maxArgs: 2, run: func(a *app, ctx context.Context, args []string, opt options) int {
		return a.cmdEpisodes(ctx, args[1], opt)
	}},
	"resolve": {readOnly: true, minArgs: 3, maxArgs: 3, run: func(a *app, ctx context.Context, args []string, opt options) int {
		ep, ok := parseEpisode(args[2], opt.json)
		if !ok {
			return 2
		}
		return a.cmdResolve(ctx, args[1], ep, opt)
	}},
	"play": {minArgs: 3, maxArgs: 3, run: func(a *app, ctx context.Context, args []string, opt options) int {
		ep, ok := parseEpisode(args[2], opt.json)
		if !ok {
			return 2
		}
		return a.cmdPlay(ctx, args[1], ep, opt.dryRun)
	}},
	"continue": {minArgs: 1, maxArgs: 1, run: func(a *app, ctx context.Context, _ []string, opt options) int {
		return a.cmdContinue(ctx, opt.dryRun)
	}},
	"catalog": {readOnly: true, minArgs: 2, maxArgs: 2, run: func(a *app, ctx context.Context, args []string, opt options) int {
		return a.cmdCatalog(ctx, args[1], opt)
	}},
	"stats": {readOnly: true, minArgs: 1, maxArgs: 1, run: func(a *app, _ context.Context, _ []string, opt options) int {
		return a.cmdStats(opt.json)
	}},
	// readOnly, хоч команда й пише: пише вона лише в папку завантажень, а не
	// в каталог даних, тож lease письменника їй не потрібен і вона працює
	// паралельно з відкритим TUI.
	"download": {readOnly: true, minArgs: 3, maxArgs: 3, run: func(a *app, _ context.Context, args []string, opt options) int {
		isRange := strings.Contains(args[2], "-")
		if opt.dryRun {
			first, last, ok := parseEpisodeRange(args[2], opt.json)
			if !ok {
				return 2
			}
			return a.cmdDownloadDryRun(args[1], first, last, isRange, opt)
		}
		// «N» — як завжди одна серія; «N-M» (навіть «3-3») — діапазон.
		if !isRange {
			ep, ok := parseEpisode(args[2], opt.json)
			if !ok {
				return 2
			}
			return a.cmdDownload(args[1], ep, ep, false, opt)
		}
		first, last, ok := parseEpisodeRange(args[2], opt.json)
		if !ok {
			return 2
		}
		return a.cmdDownload(args[1], first, last, true, opt)
	}},
	// Команди нижче теж readOnly з тієї самої причини, що й download: вони
	// міняють папку завантажень, а не каталог даних.
	"upgrade": {readOnly: true, minArgs: 2, maxArgs: 3,
		flags: []string{"--dir", "--kind", "--studio", "--quality", "--dry-run", "--keep-going", "--progress", "--stall-timeout"},
		run: func(a *app, _ context.Context, args []string, opt options) int {
			return a.cmdUpgrade(args[1:], opt)
		}},
	"remove": {readOnly: true, minArgs: 3, maxArgs: 3, flags: []string{"--dir", "--dry-run"},
		run: func(a *app, _ context.Context, args []string, opt options) int {
			return a.cmdRemove(args[1], args[2], opt)
		}},
	"trash": {readOnly: true, minArgs: 2, maxArgs: 3, flags: []string{"--films", "--dir", "--dry-run", "--expired", "--replaced-limit"},
		run: func(a *app, _ context.Context, args []string, opt options) int {
			return a.cmdTrash(args[1:], opt)
		}},
	"downloads": {readOnly: true, minArgs: 1, maxArgs: 1, run: func(a *app, _ context.Context, _ []string, opt options) int {
		return a.cmdDownloads(opt)
	}},
}

func run(args []string) (code int) {
	var opt options
	// жоден panic не долітає до користувача — ані з TUI, ані з headless-команди
	defer func() {
		if r := recover(); r != nil {
			text := i18n.MsgInternalFailure
			if opt.debug {
				text += "\n" + provider.CleanText(fmt.Sprint(r))
			}
			fail(opt.json, i18n.CodeInternal, text)
			code = 1
		}
	}()

	// --json шукається заздалегідь: помилка вжитку в прапорці перед ним теж
	// має прийти JSON-рядком.
	opt.json = slices.Contains(args, "--json")
	opt.replacedLimit = -1
	var positional []string
	// Індексний цикл, а не range: --quality і --dir приймають значення як
	// окремим аргументом, так і через `=`. Невідомі --x лишаються позиційними,
	// як і раніше, — про них скаже таблиця команд.
	for i := 0; i < len(args); i++ {
		a := args[i]
		if strings.HasPrefix(a, "--") {
			name, _, _ := strings.Cut(a, "=")
			opt.used = append(opt.used, name)
		}
		switch {
		case a == "--json":
			opt.json = true
		case a == "--dry-run":
			opt.dryRun = true
		case a == "--debug":
			opt.debug = true
		case a == "--fresh":
			opt.fresh = true
		case a == "--dub":
			opt.dub = true
		case a == "--version":
			opt.version = true
		case a == "--keep-going":
			opt.keepGoing = true
		case a == "--progress":
			opt.progress = true
		case a == "--replace":
			opt.replace = true
		case a == "--films":
			opt.films = true
		case a == "--expired":
			opt.expired = true
		case isFlag(a, "--replaced-limit"):
			v, ok := flagValue(args, &i, "--replaced-limit")
			if !ok {
				return usageError(opt.json)
			}
			n, err := strconv.Atoi(v)
			if err != nil || n < 0 || n > maxReplacedLimit {
				return usageError(opt.json)
			}
			opt.replacedLimit = n
		case isFlag(a, "--stall-timeout"):
			v, ok := flagValue(args, &i, "--stall-timeout")
			if !ok {
				return usageError(opt.json)
			}
			d, err := time.ParseDuration(v)
			if err != nil || d < 0 {
				return usageError(opt.json)
			}
			opt.stallTimeout, opt.stallSet = d, true
		case isFlag(a, "--quality"):
			v, ok := flagValue(args, &i, "--quality")
			if !ok {
				return usageError(opt.json)
			}
			n, err := strconv.Atoi(v)
			if err != nil || n <= 0 {
				return usageError(opt.json)
			}
			opt.quality = n
		case isFlag(a, "--dir"):
			v, ok := flagValue(args, &i, "--dir")
			if !ok {
				return usageError(opt.json)
			}
			opt.dir = v
		case isFlag(a, "--studio"):
			v, ok := flagValue(args, &i, "--studio")
			if !ok || provider.CleanText(v) == "" {
				return usageError(opt.json)
			}
			opt.release.Studio = v
		case isFlag(a, "--kind"):
			v, ok := flagValue(args, &i, "--kind")
			if !ok {
				return usageError(opt.json)
			}
			kind, ok := playback.ParseKindFilter(v)
			if !ok {
				return usageError(opt.json)
			}
			opt.release.Kind = kind
		case isFlag(a, "--layout"):
			v, ok := flagValue(args, &i, "--layout")
			if !ok {
				return usageError(opt.json)
			}
			layout, ok := download.ParseLayout(v)
			if !ok {
				return usageError(opt.json)
			}
			opt.layout = layout
		default:
			positional = append(positional, a)
		}
	}
	// --version важливіший за будь-яку команду і не потребує каталогу даних
	if opt.version {
		return cmdVersion(opt.json)
	}
	// без аргументів — TUI (потрібен термінал)
	if len(positional) == 0 {
		return runTUI(opt.debug)
	}
	if positional[0] == "version" {
		if len(positional) != 1 {
			return usageError(opt.json)
		}
		return cmdVersion(opt.json)
	}

	cmd, ok := commands[positional[0]]
	// Серія у фільму одна, тож її номер можна не писати.
	if cmd.minArgs == 3 && len(positional) == 2 {
		if _, _, film := filmSite(positional[1]); film {
			positional = append(positional, "1")
		}
	}
	if !ok || len(positional) < cmd.minArgs || (cmd.maxArgs > 0 && len(positional) > cmd.maxArgs) {
		return usageError(opt.json)
	}
	if cmd.flags != nil {
		for _, name := range opt.used {
			if name != "--json" && name != "--debug" && !slices.Contains(cmd.flags, name) {
				return usageError(opt.json)
			}
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	a, err := newApp(cmd.readOnly || (opt.dryRun && (positional[0] == "play" || positional[0] == "continue")))
	if err != nil {
		failErr(opt.json, opt.debug, err)
		return 1
	}
	defer a.Close()
	a.debug = opt.debug
	a.json = opt.json
	return cmd.run(a, ctx, positional, opt)
}

// usageError — помилка вжитку: довідка (або її JSON-форма) і код 2.
func usageError(jsonOut bool) int {
	fail(jsonOut, i18n.CodeUsage, i18n.MsgUsage)
	return 2
}

// version — версія збірки. Реліз підставляє її через
// -ldflags "-X main.version=<тег>" (.goreleaser.yaml); без цього береться
// версія модуля, яку Go вшиває з git (go build / go install), інакше "dev".
var version = ""

// features — кожен етап дописує в кінець назви доданих можливостей.
var features = []string{"dry_run_range", "layout_plex", "error_reason", "info", "layout_auto", "download_range", "progress", "next_season", "continue", "catalog", "stats", "trash", "remove", "replace", "upgrade", "films"}

func buildVersion() string {
	if version != "" {
		return version
	}
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" && info.Main.Version != "(devel)" {
		return info.Main.Version
	}
	return "dev"
}

func cmdVersion(jsonOut bool) int {
	if jsonOut {
		return printJSON(struct {
			Version  string   `json:"version"`
			Features []string `json:"features"`
		}{buildVersion(), features})
	}
	outf(i18n.MsgVersion+"\n", buildVersion())
	return 0
}

// isFlag розпізнає обидві форми прапорця зі значенням: `--x V` і `--x=V`.
func isFlag(arg, name string) bool {
	return arg == name || strings.HasPrefix(arg, name+"=")
}

// flagValue дістає значення прапорця, посуваючи індекс циклу, коли значення
// йде окремим аргументом. Порожнє значення і наступний прапорець замість
// нього — помилка вжитку: `--dir --json` майже напевно означає забутий шлях,
// а не папку з такою назвою.
func flagValue(args []string, i *int, name string) (string, bool) {
	if v, ok := strings.CutPrefix(args[*i], name+"="); ok {
		return v, v != ""
	}
	if *i+1 >= len(args) || args[*i+1] == "" || strings.HasPrefix(args[*i+1], "--") {
		return "", false
	}
	*i++
	return args[*i], true
}

// shellQuote друкує argv так, щоб рядок можна було вставити в оболонку без
// змін: назва тайтлу містить пробіли, а адреса потоку — `?` і `&`.
// Керуючі символи лишаються як є — --dry-run має показувати справжній argv,
// а не його очищену копію; вони вже всередині лапок, а сам текст назви
// почистив provider.CleanText вище за течією.
func shellQuote(args []string) string {
	out := make([]string, 0, len(args))
	for _, a := range args {
		out = append(out, shellQuoteArg(a))
	}
	return strings.Join(out, " ")
}

func shellQuoteArg(s string) string {
	if s != "" && !strings.ContainsFunc(s, shellNeedsQuote) {
		return s
	}
	// POSIX: усередині одинарних лапок спецсимволів немає, а сама лапка
	// закривається, екранується і відкривається знову.
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func shellNeedsQuote(r rune) bool {
	switch {
	case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		return false
	}
	return !strings.ContainsRune("_@%+=:,./-", r)
}

func runTUI(debug bool) (code int) {
	// жоден panic не долітає до користувача: bubbletea відновлює термінал,
	// а тут — останній рубіж
	defer func() {
		if r := recover(); r != nil {
			errln(i18n.MsgInternalFailure)
			if debug {
				errln(provider.CleanText(fmt.Sprint(r)))
			}
			code = 1
		}
	}()
	if fi, _ := os.Stdout.Stat(); fi == nil || fi.Mode()&os.ModeCharDevice == 0 {
		errln(i18n.MsgNeedTTY)
		return 2
	}
	a, err := newApp(false)
	if err != nil {
		errln(i18n.ErrorTextWithDebug(err, debug))
		return 1
	}
	defer a.Close()
	a.debug = debug
	// Сигнали ловить контекст, а не bubbletea: модель має встигнути закрити
	// плеєр і злити журнал до виходу (див. ui.Run).
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	eng := a.engine()
	// Черга завантажень живе стільки, скільки процес. Close ідемпотентний і
	// його кличе ще й модель на виході — тут defer лише гарантує, що жоден
	// шлях виходу (зокрема panic) не лишить недокачаний .part на диску.
	// Один Fetcher на менеджер і на екран якості: обидва мають ходити тим самим
	// транспортом, що й решта застосунку (фікстури, тести).
	fetcher := download.NewFetcher(a.rt)
	mgr := download.NewManager(fetcher)
	defer mgr.Close()
	// пульт живе стільки, скільки процес: між серіями сторінка каже «нічого не грає»
	run, err := startRemote(a.store, eng.Live, a.cfg.Remote)
	defer func() { run.Close() }() // замикання: після перезапуску run уже інший
	opts := ui.Options{
		Debug:        debug,
		Cfg:          a.cfg,
		DataDir:      a.dataDir,
		Remote:       run.info(err),
		DetectPlayer: detectPlayer,
		Downloads:    mgr,
		Fetcher:      fetcher,
		// Гарячий перезапуск з екрана налаштувань: нова адреса видна одразу.
		RestartRemote: func(mode string) ui.RemoteInfo {
			run.Close()
			var err error
			run, err = startRemote(a.store, eng.Live, mode)
			return run.info(err)
		},
	}
	if err := ui.Run(ctx, eng, opts); err != nil {
		a.printCommandError(err)
		return 1
	}
	return 0
}

// doctorReport — стан системи для людини і для --json.
type doctorReport struct {
	Players   []doctorPlayer       `json:"players"`
	DataDir   string               `json:"data_dir"`
	Download  doctorDownload       `json:"download"`
	Films     doctorDownload       `json:"films"`
	Providers []doctorProviderInfo `json:"providers"`
	Remote    doctorRemote         `json:"remote"`
}

// doctorDownload — стан папки завантажень. Відсутня папка не є помилкою і не
// псує код виходу: її створить перше завантаження, а doctor нічого не створює.
type doctorDownload struct {
	Dir       string `json:"dir"`
	Exists    bool   `json:"exists"`
	Writable  bool   `json:"writable"`
	FreeBytes int64  `json:"free_bytes,omitempty"`
	Message   string `json:"message,omitempty"`
}

// downloadDoctor: label — чия це папка («завантаження» або «фільми»).
func downloadDoctor(label, dir string) doctorDownload {
	d := doctorDownload{Dir: dir}
	d.Exists, d.Writable, d.FreeBytes = store.ProbeDownloadDir(dir)
	switch {
	case !d.Exists:
		d.Message = fmt.Sprintf(i18n.MsgDownloadDirNew, label, dir)
	case !d.Writable:
		d.Message = fmt.Sprintf(i18n.MsgDownloadDirNoWrite, label, dir)
	default:
		d.Message = fmt.Sprintf(i18n.MsgDownloadDirLine, label, dir, i18n.Bytes(d.FreeBytes))
	}
	return d
}

type doctorPlayer struct {
	ID      string `json:"id"`
	Found   bool   `json:"found"`
	Default bool   `json:"default"`
}

type doctorProviderInfo struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Alive bool   `json:"alive"`
	// Reason — чому Alive=false, ті самі значення, що й reason у JSON-помилках.
	Reason  string     `json:"reason,omitempty"`
	LastOK  *time.Time `json:"last_ok,omitempty"`
	Message string     `json:"message,omitempty"`
}

// doctorProviders питає всі сайти одночасно: один мертвий не затримує решти.
// Alive означає «пошук працює». Слово «сезон» є в сотнях назв аніме, тож порожня
// видача від аніме-сайту — теж поломка; у фільмів вона може бути справжньою.
func (a *app) doctorProviders(ctx context.Context) []doctorProviderInfo {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	type source interface {
		ID() string
		Name() string
		Search(ctx context.Context, query string, page int) (provider.Page, error)
	}
	sources := []source{a.provider.Anime}
	for _, site := range a.provider.Films.Sites() {
		sources = append(sources, site)
	}
	checks := make([]error, len(sources))
	var wg sync.WaitGroup
	for i, p := range sources {
		wg.Go(func() {
			page, err := p.Search(ctx, "сезон", 1)
			if err == nil && len(page.Titles) == 0 && p.ID() == a.provider.Anime.ID() {
				err = errs.ErrSearchDown
			}
			checks[i] = err
		})
	}
	wg.Wait()

	health := a.store.LoadHealth()
	out := make([]doctorProviderInfo, len(sources))
	for i, p := range sources {
		out[i] = doctorProviderInfo{ID: p.ID(), Name: p.Name(), Alive: checks[i] == nil}
		if checks[i] == nil {
			health.Providers[p.ID()] = time.Now()
			_ = a.store.SaveHealth(health)
		} else {
			reason, _ := errs.ReasonOf(checks[i])
			out[i].Reason = string(reason)
			out[i].Message = i18n.ErrorTextWithDebug(checks[i], a.debug)
		}
		if t, ok := health.Providers[p.ID()]; ok {
			out[i].LastOK = &t
		}
	}
	return out
}

func (a *app) cmdDoctor(ctx context.Context, jsonOut bool) int {
	rep := doctorReport{}
	for _, id := range []string{"vlc", "mpv"} {
		rep.Players = append(rep.Players, doctorPlayer{
			ID:      id,
			Found:   player.Found(id),
			Default: id == a.cfg.Player,
		})
	}
	rep.DataDir, _ = store.DataDir()
	rep.Download = downloadDoctor(i18n.MsgDirAnime, a.cfg.DownloadDir)
	rep.Films = downloadDoctor(i18n.MsgDirFilms, a.cfg.FilmsDir)
	rep.Remote = a.doctorRemoteReport()

	rep.Providers = a.doctorProviders(ctx)

	if jsonOut {
		return printJSON(rep)
	}
	foundPlayer := false
	for _, p := range rep.Players {
		if p.Found {
			foundPlayer = true
			outf(i18n.MsgDoctorPlayerOK+"\n", p.ID)
		} else {
			outf(i18n.MsgDoctorPlayerMissing+"\n", p.ID)
		}
	}
	if !foundPlayer {
		outln(playerInstallHint())
	}
	outf(i18n.MsgDoctorDataDir+"\n", rep.DataDir)
	outln(rep.Download.Message)
	outln(rep.Films.Message)
	printDoctorRemote(rep.Remote)
	for _, p := range rep.Providers {
		if p.Alive {
			outf(i18n.MsgDoctorProviderOK+"\n", p.Name)
		} else {
			last := i18n.MsgDoctorNever
			if p.LastOK != nil {
				last = p.LastOK.Format("2006-01-02 15:04")
			}
			text := i18n.MsgDoctorProviderDown
			if p.Reason == string(errs.ReasonSearchDown) {
				text = i18n.MsgDoctorSearchDown
			}
			outf(text+"\n", p.Name, last)
		}
	}
	return 0
}

func (a *app) cmdImport(path string) int {
	f, err := os.Open(path)
	if err != nil {
		a.printCommandError(err)
		return 1
	}
	defer func() { _ = f.Close() }()
	if err := a.store.Import(f); err != nil {
		a.printCommandError(err)
		return 1
	}
	outln(i18n.MsgImported)
	return 0
}

func parseEpisode(s string, jsonOut bool) (int, bool) {
	ep, err := strconv.Atoi(s)
	if err != nil || ep < 1 {
		fail(jsonOut, i18n.CodeUsage, fmt.Sprintf(i18n.MsgBadEpisode, s))
		return 0, false
	}
	return ep, true
}

// parseEpisodeRange — «N» або «N-M» (лише для download), не ширше за
// maxRangeSpan серій.
func parseEpisodeRange(s string, jsonOut bool) (int, int, bool) {
	firstText, lastText, isRange := strings.Cut(s, "-")
	first, err := strconv.Atoi(firstText)
	last := first
	if err == nil && isRange {
		last, err = strconv.Atoi(lastText)
	}
	if err != nil || first < 1 || last < first || last-first >= maxRangeSpan {
		fail(jsonOut, i18n.CodeUsage, fmt.Sprintf(i18n.MsgBadEpisode, s))
		return 0, 0, false
	}
	return first, last, true
}

// filmSite — сайт із title-id фільму «<сайт>:<слаг>».
func filmSite(id string) (site provider.FilmSite, slug string, ok bool) {
	siteID, slug, _ := strings.Cut(id, ":")
	site, ok = filmSites(nil).Site(siteID)
	return site, slug, ok
}

// title-id: "<slug>" або "anitube:<slug>" — аніме, "<сайт фільмів>:<slug>" — фільм.
// Слаг приходить з командного рядка, тому провайдер його валідує; невалідний
// аргумент — помилка вжитку (код 2). Назва — з бібліотеки, якщо тайтл у ній є.
// sync: читає Lib.
func (a *app) refFromID(id string) (provider.TitleRef, bool) {
	parse, slug := anitube.RefFromSlug, strings.TrimPrefix(id, a.provider.Anime.ID()+":")
	if site, filmSlug, ok := filmSite(id); ok {
		parse, slug = site.RefFromSlug, filmSlug
	}
	ref, err := parse(slug)
	if err != nil {
		fail(a.json, i18n.CodeUsage, fmt.Sprintf(i18n.MsgBadTitleID, id))
		return provider.TitleRef{}, false
	}
	if t := a.lib.TitleByRef(ref); t != nil {
		ref.Name = t.Name // за нею фільм знаходиться на іншому сайті, коли свій мовчить
	}
	return ref, true
}

func titleID(r provider.TitleRef) string { return r.Provider + ":" + r.Slug }

// namedRef дописує в ref назву тайтлу. Слаг із командного рядка її не несе, а
// назва тече далі на диск (папка, ім'я файла, sidecar, marker) і в бібліотеку —
// без неї headless-запуск лишав би скрізь слаг. Назву з бібліотеки вже поставив
// refFromID, решту знає сайт. Помилка іменування не фатальна:
// краще папка зі слагом, ніж перерване завантаження чи перегляд.
func (a *app) namedRef(ctx context.Context, ref provider.TitleRef) provider.TitleRef {
	if ref.Name != "" {
		return ref
	}
	if name, err := a.provider.TitleName(ctx, ref); err == nil {
		ref.Name = name
	}
	return ref
}

// cmdSearch шукає в одному джерелі: аніме, а з --films — фільми. Спільний список,
// як у TUI, зламав би скрипти, що чекають від search лише аніме.
func (a *app) cmdSearch(ctx context.Context, q string, opt options) int {
	var source provider.Provider = a.provider.Anime
	if opt.films {
		source = a.provider.Films
	}
	page, err := source.Search(ctx, q, 1)
	if err != nil {
		a.printCommandError(err)
		return 1
	}
	if opt.json {
		if page.Partial {
			printJSONWarning(i18n.TuiSearchPartial)
		}
		// Порожня видача — це [], а не null: скрипти чекають на список.
		return printJSON(append([]provider.TitleCard{}, page.Titles...))
	}
	if page.Partial {
		errln(i18n.TuiSearchPartial)
	}
	if len(page.Titles) == 0 {
		outln(i18n.MsgNothingFound)
		return 0
	}
	for _, r := range page.Titles {
		outf("%s\t%s\t%s\t%s\n", titleID(r.TitleRef), r.Name, cardYear(r), cardRating(r))
	}
	return 0
}

// printJSONWarning — попередження поруч з успішною відповіддю --json: рядок на
// stderr, як і помилки, щоб stdout лишався самою відповіддю.
func printJSONWarning(message string) {
	line, _ := json.Marshal(map[string]map[string]string{"warning": {"code": "partial", "message": message}})
	errln(string(line))
}

// Метадані картки — необов'язкові: відсутнє значення лишає колонку порожньою,
// щоб рядок залишався розбірним по табуляціях.
func cardYear(card provider.TitleCard) string {
	if card.Year <= 0 {
		return ""
	}
	return strconv.Itoa(card.Year)
}

func cardRating(card provider.TitleCard) string {
	if card.Rating <= 0 {
		return ""
	}
	return "★" + strconv.FormatFloat(card.Rating, 'f', -1, 64)
}

func (a *app) cmdEpisodes(ctx context.Context, id string, opt options) int {
	ref, ok := a.refFromID(id)
	if !ok {
		return 2
	}
	eps, offline, err := a.engine().EpisodeListing(ctx, ref, opt.fresh)
	if err != nil {
		a.printCommandError(err)
		return 1
	}
	if offline && !opt.json {
		errln(i18n.MsgOfflineCache)
	}
	if opt.json {
		return printJSON(eps)
	}
	for _, e := range eps {
		parts := make([]string, 0, len(e.Releases))
		for _, r := range e.Releases {
			if r.Playable != nil && !*r.Playable {
				parts = append(parts, fmt.Sprintf(i18n.MsgEpisodeReleaseUnplayable, i18n.StudioName(r.Studio), r.Kind))
				continue
			}
			parts = append(parts, fmt.Sprintf("%s (%s)", i18n.StudioName(r.Studio), r.Kind))
		}
		outf("%d\t%s\n", e.Number, strings.Join(parts, ", "))
	}
	return 0
}

func (a *app) cmdResolve(ctx context.Context, id string, ep int, opt options) int {
	ref, ok := a.refFromID(id)
	if !ok {
		return 2
	}
	eng := a.engineWithoutPlayer()
	cands, err := eng.ResolveAllFiltered(ctx, ref, ep, opt.release, eng.Prefs)
	if err != nil || len(cands) == 0 {
		if err == nil {
			err = fmt.Errorf("серія %d: порожній список потоків: %w", ep, errs.ErrNoStream)
		}
		a.printCommandError(err)
		return 1
	}
	if opt.json {
		return printJSON(cands)
	}
	for _, c := range cands {
		outf("%s\t%s\t%s\t%s\n", c.Studio, c.Kind, c.Host, c.Stream.URL)
	}
	return 0
}

func (a *app) printCommandError(err error) { failErr(a.json, a.debug, err) }

func (a *app) engine() *playback.Engine {
	eng := a.engineWithoutPlayer()
	eng.Player, eng.PlayerFallback, _ = detectPlayer(a.cfg.Player)
	eng.Autoplay = a.cfg.Autoplay == "always"
	eng.JournalInterval = journalInterval
	// Live є завжди: без пульта воно нічого не коштує, а екран налаштувань
	// має куди дивитися, коли пульт вмикають із «вимкнено».
	eng.Live = newLive()
	return eng
}

// engineWithoutPlayer потрібен для --dry-run: команда має будуватися без
// пошуку встановлених програм і працювати навіть на системі без плеєрів.
func (a *app) engineWithoutPlayer() *playback.Engine {
	return &playback.Engine{
		Provider:   a.provider,
		Extractors: a.extractors,
		Store:      a.store,
		Lib:        a.lib,
		// Папка завантажень потрібна кожному рушію, а не лише TUI: headless
		// play мусить знаходити збережену серію так само, як Enter у списку.
		DownloadDir: a.cfg.DownloadDir,
		FilmsDir:    a.cfg.FilmsDir,
		Prefs: library.Prefs{
			FavoriteStudio: a.cfg.FavoriteStudio,
			PreferKind:     provider.Kind(a.cfg.PreferKind),
		},
	}
}

func (a *app) cmdPlay(_ context.Context, id string, ep int, dryRun bool) int {
	sigCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	ref, ok := a.refFromID(id)
	if !ok {
		return 2
	}
	// Назва потрібна до першого запису: Begin заводить тайтл у бібліотеці, і
	// без неї домівка показувала б слаг. Тайм-аут той самий, що й у резолюції.
	nameCtx, cancelName := context.WithTimeout(sigCtx, 60*time.Second)
	ref = a.namedRef(nameCtx, ref)
	cancelName()

	var eng *playback.Engine
	if dryRun {
		eng = a.engineWithoutPlayer()
	} else {
		eng = a.engine()
		// Помилка не фатальна: без пульта play працює як досі, тому спершу
		// звіт, а run (порожній або живий) закривається однаково.
		run, err := startRemote(a.store, eng.Live, a.cfg.Remote)
		run.reportRemoteErr(err, a.debug)
		defer run.Close()
		run.announce()
	}

	eng.Live.BeginChain(ref)
	defer eng.Live.EndChain()

	for {
		label := i18n.EpisodeLabel(eng.IsFilm(ref), ep)
		outf(i18n.MsgResolving+"\n", label)
		resolveCtx, cancel := context.WithTimeout(sigCtx, 60*time.Second)
		res, err := eng.Resolve(resolveCtx, ref, ep, func(playback.Event) { outln(i18n.MsgTryingNext) })
		cancel()
		if err != nil {
			a.printCommandError(err)
			return 1
		}
		if text, ok := res.Warning(); ok {
			errf("%s\n", text)
		}
		if res.StartSec > 0 {
			outf(i18n.MsgResume+"\n", int(res.StartSec)/60, int(res.StartSec)%60)
		}
		outf(i18n.MsgPickedSource+"\n", i18n.StudioName(res.Source.Studio), res.Source.Kind, res.HostID)

		if dryRun {
			cmd := player.ByID(a.cfg.Player).Command(res.Stream.URL, res.MediaTitle, res.Stream.Headers, res.StartSec)
			outln(shellQuote(cmd.Args))
			return 0
		}

		if eng.PlayerFallback {
			outf(i18n.MsgPlayerFallback+"\n", eng.Player.ID())
		}
		outln(i18n.MsgLaunchingPlayer)
		// Пульт має бачити список серій і в headless: цикл послідовний, тож
		// читання бібліотеки тут не порушує правила 10.
		publishPlaylist(sigCtx, eng, ref, ep)
		result, err := eng.PlayWithObserver(sigCtx, res, func(err error) {
			if err == nil {
				errln(i18n.MsgJournalRecovered)
			} else {
				errln(i18n.MsgJournalFailed)
				if a.debug {
					errln(provider.CleanText(err.Error()))
				}
			}
		})
		if errors.Is(err, errs.ErrNoPlayer) {
			errln(i18n.MsgNoPlayer)
			errln(playerInstallHint())
			return 1
		}
		if err != nil {
			a.printCommandError(err)
			return 1
		}
		if result.PinnedStudio != "" {
			outf(i18n.MsgStudioPinned+"\n", result.PinnedStudio)
		}
		if result.Completed {
			outf(i18n.MsgEpisodeDone+"\n", label)
		} else if result.PositionSec > 0 {
			outf(i18n.MsgProgressSaved+"\n", int(result.PositionSec)/60, int(result.PositionSec)%60)
		}
		if result.Reason == player.EndError {
			a.printCommandError(errs.ErrPlayer)
			return 1
		}
		if sigCtx.Err() != nil || result.Intent == playback.IntentStop {
			return 0
		}
		if result.Intent == playback.IntentNone && (result.Reason != player.EndEOF || (result.SessionLimit.Enabled && result.SessionLimit.Remaining == 0) || (!result.SessionLimit.Enabled && !eng.Autoplay)) {
			return 0
		}

		episodesCtx, cancel := context.WithTimeout(sigCtx, 60*time.Second)
		episodes, _, err := eng.EpisodesCached(episodesCtx, ref)
		cancel()
		if err != nil {
			// Провайдер спіткнувся між серіями: список із диска будь-якого віку
			// кращий за обірваний ланцюжок — саме за ним ця серія й грала.
			cached, _, found := eng.Store.LoadEpisodes(ref)
			if !found {
				break
			}
			episodes = cached
		}
		next, ok := playback.ContinueEpisode(result, nil, sigCtx.Err() != nil, ref, ep, episodes, eng.Autoplay)
		if !ok {
			break
		}
		ep = next
	}
	return 0
}

func playerInstallHint() string {
	if runtime.GOOS == "darwin" {
		return i18n.MsgInstallHintMac
	}
	return i18n.MsgInstallHintLinux
}

func printJSON(v any) int {
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		// Запис на stdout зламався посеред об'єкта (закритий пайп): JSON-помилка
		// тут нічого не врятує, тож лишається текст.
		errln(i18n.ErrorText(err))
		return 1
	}
	return 0
}
