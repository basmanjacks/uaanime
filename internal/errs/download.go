package errs

import "errors"

// Сентинели завантаження на диск. Кожен — окремий клас для i18n.ErrorText:
// «немає місця», «нема доступу», «зашифровано» і «протухло» вимагають різних
// дій від людини, тож не можуть ховатися за спільним «джерело зламалось».
var (
	ErrDiskFull      = errors.New("недостатньо місця на диску")
	ErrNoWriteAccess = errors.New("немає доступу на запис")
	ErrCancelled     = errors.New("скасовано")
	// ErrEncryptedStream — потік має #EXT-X-KEY. Ми нічого не обходимо
	// (правило 8): це відмова зберігати, а не поломка джерела.
	ErrEncryptedStream = errors.New("потік зашифровано")
	// ErrUnsupportedStream — формат, який не склеїти в один .ts: fMP4
	// (#EXT-X-MAP), #EXT-X-BYTERANGE або live-плейлист без #EXT-X-ENDLIST.
	ErrUnsupportedStream = errors.New("формат потоку не підтримується")
	// ErrStreamExpired — підписане посилання протухло посеред завантаження
	// (403/404 на сегменті); ретрай не допоможе, потрібна нова резолюція.
	ErrStreamExpired = errors.New("посилання на відео застаріло")
	// ErrAlreadySaved — файл того самого релізу й якості вже лежить на диску.
	ErrAlreadySaved = errors.New("серія вже збережена")
	// ErrSavedFileMissing — файл, явно вибраний у списку, вже видалено.
	ErrSavedFileMissing = errors.New("збереженого файла немає")
	// ErrDownloadBusy — інший процес тримає lock цього тайтлу.
	ErrDownloadBusy = errors.New("інше завантаження цього тайтлу триває")
	// ErrLayoutConflict — --layout auto не може обрати розкладку: тайтл у кількох
	// теках чи розкладках або бот переносить теки (прапорець міграції).
	ErrLayoutConflict = errors.New("розкладку тайтлу на диску не визначено однозначно")
	// ErrStalled — завдання жодного байта тіла не отримало за Job.StallTimeout
	// (рахуючи від старту, тож зависла резолюція теж сюди). Це не скасування:
	// людина нічого не натискала, і повтор пізніше доречний.
	ErrStalled = errors.New("завантаження зависло")

	// Кошик і заміна файлів.

	// ErrPlaying — файл серії зараз відтворює плеєр: заміну чи прибирання
	// варто повторити пізніше.
	ErrPlaying = errors.New("серія зараз відтворюється")
	// ErrOtherFilesystem — тека тайтлу на іншій ФС, ніж кошик: перенести можна
	// було б лише копіюванням із видаленням, а цього ми не робимо.
	ErrOtherFilesystem = errors.New("тека тайтлу на іншому диску, ніж кошик")
	// ErrFileDamaged — завантажене не пройшло перевірку цілісності.
	ErrFileDamaged = errors.New("завантажений файл пошкоджено")
	// ErrDurationMismatch — нова версія помітно коротша чи довша за стару.
	ErrDurationMismatch = errors.New("нова версія має іншу тривалість")
	// ErrVoiceLoss — заміна забрала б озвучення: субтитри (навіть у кращій
	// якості) озвученого файла не замінюють ніколи.
	ErrVoiceLoss = errors.New("заміна забрала б озвучення")
	// ErrNoBetterQuality — вищої якості, ніж на диску, немає.
	ErrNoBetterQuality = errors.New("вищої якості немає")
	// ErrNotNeeded — серія вже така, як просять.
	ErrNotNeeded = errors.New("заміна не потрібна")
	// ErrTrashMissing — такого запису в кошику немає.
	ErrTrashMissing = errors.New("запису в кошику немає")
	// ErrTrashDamaged — індекс запису не читається або не збігається з вмістом:
	// такий запис не відновлюється й не видаляється.
	ErrTrashDamaged = errors.New("запис кошика пошкоджено")
	// ErrRestoreConflict — місце файла вже зайняте: відновлення не перезаписує.
	ErrRestoreConflict = errors.New("місце файла зайняте")
)
