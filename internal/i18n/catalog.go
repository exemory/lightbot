package i18n

import "fmt"

// Catalog is every user-visible string of one language. All texts are
// Telegram HTML; string arguments of the format functions must already be
// HTML-escaped by the caller. Every field must be set in every language
// (enforced by a test).
type Catalog struct {
	// Name is the native language name for the language picker.
	Name string

	// --- live message (render) ---

	Weekdays    [7]string // indexed by time.Weekday (Sunday first)
	Today       string    // day titles: "Today, Tue 15.12"
	Tomorrow    string
	Yesterday   string
	TodayRef    string // lowercase, inside sentences: "Schedule for today"
	TomorrowRef string // lowercase: "tomorrow 02:00", "Schedule for tomorrow"

	QueueOne  string // "Queue" 1.1
	QueueMany string // "Queues" 4.2, 5.2

	NoAddress   string // header without address and queue
	NoDataToday string
	PowerOn     string
	PowerOff    string
	MaybeOff    string // status: outage possible now
	Until       string // "until 22:00"
	From        string // "from 17:00"

	NotPublished    string // day without published schedule
	PossibleOutages string // "possible outages: 08:00–12:00"
	AllDayOn        string // day line: no outages at all
	PossibleSuffix  string // "🟡 23:00–24:00 possible"
	UpdatedBy       string // footer: "Updated by DTEK: 15.12 16:06"
	StaleFooter     string
	StaleStub       string
	AndMore         func(n int) string // range list overflow, with leading space: " and 2 more"

	// --- change summary (render.ChangeLine) ---

	Changed         string // "⚡ Schedule changed"
	ChangeOff       string // "power off 17:00–22:00"
	ChangeMaybe     string // "outage possible 23:00–24:00"
	ChangeCancelled string // "outage cancelled 19:00–21:30"
	ChangeWithdrawn string
	PublishedFor    string // "📅 Schedule for" tomorrow: …
	PublishedAllOn  string // published day without outages
	Ended           string // "✅ Ended": <outage kind>
	ScheduleUpdated string // generic first line of a notification

	// --- commands ---

	CmdSchedule string
	CmdAddress  string
	CmdQueue    string // /address without an address directory
	CmdLanguage string
	CmdStart    string
	CmdStop     string
	CmdHelp     string

	// --- live keyboard (three in a row: keep short) ---

	BtnRefresh   string
	BtnAddress   string
	BtnQueue     string
	BtnAlertsOn  string
	BtnAlertsOff string

	// --- messages and toasts ---

	HelpDirectory  string // /help with the address directory (dtek mode)
	HelpQueues     string // /help without it (mirror mode)
	GreetDirectory string
	GreetQueues    string
	UnknownCommand string
	NotSetUp       string
	Stopped        string

	ToastStart         string
	ToastSetupFirst    string
	ToastRefreshed     string
	ToastRefreshFailed string
	ToastAlertsOn      string
	ToastAlertsOff     string

	LanguagePrompt string
	LanguageSet    string // toast / confirmation after switching to this language

	// --- address wizard ---

	AskCity            string
	AskStreet          string
	AskHouse           string
	StaleButton        string
	NoneFits           string
	Manual             string // DTEK unavailable: manual queue pick
	NoHouses           string
	QueuePick          string // wizard start without an address directory
	ChooseTown         string
	ChooseStreet       string
	ChooseHouse        string
	ChooseQueue        string
	ChooseQueueButtons string
	HouseGone          string // followed by AskHouse
	NoQueueForHouse    string

	CityNotFound        func(query string) string
	StreetNotFound      func(query, city string) string
	HouseNotFound       func(query string) string
	TownTitle           func(city string) string // prompt title line incl. trailing newline
	AddressTitle        func(addr string) string // prompt title line incl. trailing newline
	SelectedAddLater    func(queue string) string
	SelectedChangeQueue func(queue string) string
	AddressSaved        func(addr, queue string) string
}

const lookupLink = `<a href="` + QueueLookupURL + `">`

var en = Catalog{
	Name: "🇬🇧 English",

	Weekdays:    [7]string{"Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"},
	Today:       "Today",
	Tomorrow:    "Tomorrow",
	Yesterday:   "Yesterday",
	TodayRef:    "today",
	TomorrowRef: "tomorrow",

	QueueOne:  "Queue",
	QueueMany: "Queues",

	NoAddress:   "📍 No address selected",
	NoDataToday: "⚪ No schedule data for today",
	PowerOn:     "🟢 Power is on",
	PowerOff:    "🔴 Power is off",
	MaybeOff:    "🟡 Outage possible",
	Until:       "until",
	From:        "from",

	NotPublished:    "schedule not published yet",
	PossibleOutages: "possible outages",
	AllDayOn:        "Power on all day ✅",
	PossibleSuffix:  "possible",
	UpdatedBy:       "Updated by DTEK",
	StaleFooter:     "⚠️ Data may be outdated",
	StaleStub:       "🕓 Outdated schedule — see the current one below",
	AndMore:         func(n int) string { return fmt.Sprintf(" and %d more", n) },

	Changed:         "⚡ Schedule changed",
	ChangeOff:       "power off",
	ChangeMaybe:     "outage possible",
	ChangeCancelled: "outage cancelled",
	ChangeWithdrawn: "part of the schedule withdrawn",
	PublishedFor:    "📅 Schedule for",
	PublishedAllOn:  "power on all day ✅",
	Ended:           "✅ Ended",
	ScheduleUpdated: "⚡ Schedule updated",

	CmdSchedule: "Show the schedule",
	CmdAddress:  "Change address",
	CmdQueue:    "Change queue",
	CmdLanguage: "Change language",
	CmdStart:    "Start / resume the bot",
	CmdStop:     "Delete my data",
	CmdHelp:     "Help",

	BtnRefresh:   "🔄 Refresh",
	BtnAddress:   "📍 Address",
	BtnQueue:     "📍 Queue",
	BtnAlertsOn:  "🔔 Alerts on",
	BtnAlertsOff: "🔕 Alerts off",

	HelpDirectory: `<b>DTEK power outage schedule bot (Kyiv region)</b>

Shows the power outage schedule for your address and lets you know when it changes.

/schedule — show the schedule
/address — change address
/language — change language
/start — start / resume
/stop — delete my data
/help — this help

There is always exactly one schedule message, the last one in the chat: when the schedule changes, the bot sends a new one (with a notification) and deletes the old one; otherwise the schedule is quietly updated in place. The 🔔/🔕 button mutes the sound for changes.

Data: dtek-krem.com.ua. This bot is not an official DTEK service.`,
	HelpQueues: `<b>DTEK power outage schedule bot (Kyiv region)</b>

Shows the power outage schedule for your queue and lets you know when it changes.

/schedule — show the schedule
/address — change queue (look up your queue by address: ` + lookupLink + `DTEK website</a>)
/language — change language
/start — start / resume
/stop — delete my data
/help — this help

There is always exactly one schedule message, the last one in the chat: when the schedule changes, the bot sends a new one (with a notification) and deletes the old one; otherwise the schedule is quietly updated in place. The 🔔/🔕 button mutes the sound for changes.

Data: DTEK schedules (dtek-krem.com.ua) via a community mirror on GitHub — delays are possible. This bot is not an official DTEK service.`,
	GreetDirectory: "Hi! I'll show the DTEK power outage schedule for your address.\nChange the bot language: /language",
	GreetQueues:    "Hi! I'll show the DTEK power outage schedule for your queue.\nChange the bot language: /language",
	UnknownCommand: "Unknown command. See /help.",
	NotSetUp:       "The bot is not set up yet. Tap /start to set it up.",
	Stopped:        "Your data has been deleted and you will get no more messages. To start again: /start.",

	ToastStart:         "Tap /start to begin.",
	ToastSetupFirst:    "Set up the bot first: /start.",
	ToastRefreshed:     "Refreshed",
	ToastRefreshFailed: "Couldn't refresh, please try again later.",
	ToastAlertsOn:      "🔔 Change alerts are on",
	ToastAlertsOff:     "🔕 Schedule changes will arrive silently",

	LanguagePrompt: "🌐 Choose the bot language:",
	LanguageSet:    "✅ Bot language: English",

	AskCity:     "📍 Enter the name of your town or village in Ukrainian (e.g. Біла Церква).",
	AskStreet:   "Enter the street name in Ukrainian (e.g. Шевченка).",
	AskHouse:    "Enter the house number (e.g. 18 or 45A).",
	StaleButton: "This button is no longer valid.",
	NoneFits:    "None of these",
	Manual: "⚠️ The DTEK website is unavailable right now, so the address can't be looked up.\n\n" +
		"You can choose your queue manually (it is shown on the DTEK website or in your personal account) — " +
		"the schedule will appear as soon as data is available. Or try again later: /address.",
	NoHouses: "⚠️ DTEK returned no houses for this street.\n\nYou can choose a queue manually or try another street: /address.",
	QueuePick: "📍 Choose your outage queue.\n\n" +
		"The bot gets schedules per queue only, so there is no address search. " +
		"You can look up your queue by address on the DTEK website: " +
		lookupLink + "dtek-krem.com.ua/ua/shutdowns</a> (or in your personal account).\n\n" +
		"Tap the button with your queue number or type it (e.g. 3.2).",
	ChooseTown:         "Choose your town:",
	ChooseStreet:       "Choose your street:",
	ChooseHouse:        "Choose your house:",
	ChooseQueue:        "Choose your queue:",
	ChooseQueueButtons: "Choose a queue with the buttons below:",
	HouseGone:          "This house is no longer listed.",
	NoQueueForHouse:    "⚠️ DTEK did not specify a queue for this house. Choose a queue manually:",

	CityNotFound: func(q string) string { return "Couldn't find the town “" + q + "”. Try spelling it differently." },
	StreetNotFound: func(q, city string) string {
		return "Couldn't find the street “" + q + "” in " + city + ". Try spelling it differently."
	},
	HouseNotFound: func(q string) string {
		return "House “" + q + "” not found on this street. Check the number and try again."
	},
	TownTitle:    func(city string) string { return "Town: <b>" + city + "</b>\n" },
	AddressTitle: func(addr string) string { return "Address: <b>" + addr + "</b>\n" },
	SelectedAddLater: func(q string) string {
		return "✅ Selected: <b>" + q + "</b>. You can add your address later: /address."
	},
	SelectedChangeQueue: func(q string) string { return "✅ Selected: <b>" + q + "</b>. Change queue: /address." },
	AddressSaved:        func(addr, q string) string { return "✅ Address saved: <b>" + addr + "</b> · " + q },
}

var uk = Catalog{
	Name: "🇺🇦 Українська",

	Weekdays:    [7]string{"Нд", "Пн", "Вт", "Ср", "Чт", "Пт", "Сб"},
	Today:       "Сьогодні",
	Tomorrow:    "Завтра",
	Yesterday:   "Вчора",
	TodayRef:    "сьогодні",
	TomorrowRef: "завтра",

	QueueOne:  "Черга",
	QueueMany: "Черги",

	NoAddress:   "📍 Адресу не обрано",
	NoDataToday: "⚪ Немає даних про графік на сьогодні",
	PowerOn:     "🟢 Світло є",
	PowerOff:    "🔴 Світла немає",
	MaybeOff:    "🟡 Можливе відключення",
	Until:       "до",
	From:        "з",

	NotPublished:    "графік ще не опубліковано",
	PossibleOutages: "можливі відключення",
	AllDayOn:        "Світло весь день ✅",
	PossibleSuffix:  "можливо",
	UpdatedBy:       "Оновлено ДТЕК",
	StaleFooter:     "⚠️ Дані можуть бути застарілими",
	StaleStub:       "🕓 Графік застарів — актуальний нижче",
	AndMore:         func(n int) string { return fmt.Sprintf(" та ще %d", n) },

	Changed:         "⚡ Графік змінився",
	ChangeOff:       "відключення",
	ChangeMaybe:     "можливе відключення",
	ChangeCancelled: "скасовано відключення",
	ChangeWithdrawn: "частину графіка відкликано",
	PublishedFor:    "📅 Графік на",
	PublishedAllOn:  "світло весь день ✅",
	Ended:           "✅ Завершено",
	ScheduleUpdated: "⚡ Графік оновлено",

	CmdSchedule: "Показати графік",
	CmdAddress:  "Змінити адресу",
	CmdQueue:    "Змінити чергу",
	CmdLanguage: "Змінити мову",
	CmdStart:    "Запустити / відновити бота",
	CmdStop:     "Видалити мої дані",
	CmdHelp:     "Довідка",

	BtnRefresh:   "🔄 Оновити",
	BtnAddress:   "📍 Адреса",
	BtnQueue:     "📍 Черга",
	BtnAlertsOn:  "🔔 Зі звуком",
	BtnAlertsOff: "🔕 Без звуку",

	HelpDirectory: `<b>Бот графіка відключень світла ДТЕК (Київщина)</b>

Показує графік відключень світла для вашої адреси й повідомляє, коли він змінюється.

/schedule — показати графік
/address — змінити адресу
/language — змінити мову
/start — запустити / відновити
/stop — видалити мої дані
/help — ця довідка

У чаті завжди одне повідомлення з графіком — останнє: коли графік змінюється, бот надсилає нове (зі сповіщенням) і видаляє старе; інакше графік тихо оновлюється на місці. Кнопка 🔔/🔕 вимикає звук для змін.

Дані: dtek-krem.com.ua. Бот не є офіційним сервісом ДТЕК.`,
	HelpQueues: `<b>Бот графіка відключень світла ДТЕК (Київщина)</b>

Показує графік відключень світла для вашої черги й повідомляє, коли він змінюється.

/schedule — показати графік
/address — змінити чергу (дізнатися чергу за адресою: ` + lookupLink + `сайт ДТЕК</a>)
/language — змінити мову
/start — запустити / відновити
/stop — видалити мої дані
/help — ця довідка

У чаті завжди одне повідомлення з графіком — останнє: коли графік змінюється, бот надсилає нове (зі сповіщенням) і видаляє старе; інакше графік тихо оновлюється на місці. Кнопка 🔔/🔕 вимикає звук для змін.

Дані: графіки ДТЕК (dtek-krem.com.ua) через спільнотне дзеркало на GitHub — можливі затримки. Бот не є офіційним сервісом ДТЕК.`,
	GreetDirectory: "Привіт! Я показуватиму графік відключень світла ДТЕК для вашої адреси.\nЗмінити мову бота: /language",
	GreetQueues:    "Привіт! Я показуватиму графік відключень світла ДТЕК для вашої черги.\nЗмінити мову бота: /language",
	UnknownCommand: "Невідома команда. Див. /help.",
	NotSetUp:       "Бота ще не налаштовано. Натисніть /start, щоб налаштувати.",
	Stopped:        "Ваші дані видалено, повідомлень більше не буде. Щоб почати знову: /start.",

	ToastStart:         "Натисніть /start, щоб почати.",
	ToastSetupFirst:    "Спершу налаштуйте бота: /start.",
	ToastRefreshed:     "Оновлено",
	ToastRefreshFailed: "Не вдалося оновити, спробуйте пізніше.",
	ToastAlertsOn:      "🔔 Сповіщення про зміни увімкнено",
	ToastAlertsOff:     "🔕 Зміни графіка надходитимуть без звуку",

	LanguagePrompt: "🌐 Оберіть мову бота:",
	LanguageSet:    "✅ Мова бота: українська",

	AskCity:     "📍 Введіть назву вашого міста чи села українською (наприклад, Біла Церква).",
	AskStreet:   "Введіть назву вулиці українською (наприклад, Шевченка).",
	AskHouse:    "Введіть номер будинку (наприклад, 18 або 45А).",
	StaleButton: "Ця кнопка вже неактуальна.",
	NoneFits:    "Жоден не підходить",
	Manual: "⚠️ Сайт ДТЕК зараз недоступний, тому знайти адресу не вдається.\n\n" +
		"Можна обрати чергу вручну (її вказано на сайті ДТЕК або в особистому кабінеті) — " +
		"графік з’явиться, щойно будуть дані. Або спробуйте пізніше: /address.",
	NoHouses: "⚠️ ДТЕК не повернув жодного будинку для цієї вулиці.\n\nМожна обрати чергу вручну або спробувати іншу вулицю: /address.",
	QueuePick: "📍 Оберіть свою чергу відключень.\n\n" +
		"Бот отримує графіки лише за чергами, тому пошуку за адресою немає. " +
		"Дізнатися свою чергу за адресою можна на сайті ДТЕК: " +
		lookupLink + "dtek-krem.com.ua/ua/shutdowns</a> (або в особистому кабінеті).\n\n" +
		"Натисніть кнопку з номером черги або введіть його (наприклад, 3.2).",
	ChooseTown:         "Оберіть населений пункт:",
	ChooseStreet:       "Оберіть вулицю:",
	ChooseHouse:        "Оберіть будинок:",
	ChooseQueue:        "Оберіть свою чергу:",
	ChooseQueueButtons: "Оберіть чергу кнопками нижче:",
	HouseGone:          "Цього будинку вже немає у списку.",
	NoQueueForHouse:    "⚠️ ДТЕК не вказав черги для цього будинку. Оберіть чергу вручну:",

	CityNotFound: func(q string) string {
		return "Не вдалося знайти населений пункт «" + q + "». Спробуйте написати інакше."
	},
	StreetNotFound: func(q, city string) string {
		return "Не вдалося знайти вулицю «" + q + "» у населеному пункті " + city + ". Спробуйте написати інакше."
	},
	HouseNotFound: func(q string) string {
		return "Будинок «" + q + "» на цій вулиці не знайдено. Перевірте номер і спробуйте ще раз."
	},
	TownTitle:    func(city string) string { return "Населений пункт: <b>" + city + "</b>\n" },
	AddressTitle: func(addr string) string { return "Адреса: <b>" + addr + "</b>\n" },
	SelectedAddLater: func(q string) string {
		return "✅ Обрано: <b>" + q + "</b>. Адресу можна додати пізніше: /address."
	},
	SelectedChangeQueue: func(q string) string {
		return "✅ Обрано: <b>" + q + "</b>. Змінити чергу: /address."
	},
	AddressSaved: func(addr, q string) string { return "✅ Адресу збережено: <b>" + addr + "</b> · " + q },
}

var ru = Catalog{
	Name: "🇷🇺 Русский",

	Weekdays:    [7]string{"Вс", "Пн", "Вт", "Ср", "Чт", "Пт", "Сб"},
	Today:       "Сегодня",
	Tomorrow:    "Завтра",
	Yesterday:   "Вчера",
	TodayRef:    "сегодня",
	TomorrowRef: "завтра",

	QueueOne:  "Очередь",
	QueueMany: "Очереди",

	NoAddress:   "📍 Адрес не выбран",
	NoDataToday: "⚪ Нет данных о графике на сегодня",
	PowerOn:     "🟢 Свет есть",
	PowerOff:    "🔴 Света нет",
	MaybeOff:    "🟡 Возможно отключение",
	Until:       "до",
	From:        "с",

	NotPublished:    "график ещё не опубликован",
	PossibleOutages: "возможны отключения",
	AllDayOn:        "Свет весь день ✅",
	PossibleSuffix:  "возможно",
	UpdatedBy:       "Обновлено ДТЭК",
	StaleFooter:     "⚠️ Данные могут быть устаревшими",
	StaleStub:       "🕓 График устарел — актуальный ниже",
	AndMore:         func(n int) string { return fmt.Sprintf(" и ещё %d", n) },

	Changed:         "⚡ График изменился",
	ChangeOff:       "отключение",
	ChangeMaybe:     "возможно отключение",
	ChangeCancelled: "отменено отключение",
	ChangeWithdrawn: "часть графика отозвана",
	PublishedFor:    "📅 График на",
	PublishedAllOn:  "свет весь день ✅",
	Ended:           "✅ Завершено",
	ScheduleUpdated: "⚡ График обновлён",

	CmdSchedule: "Показать график",
	CmdAddress:  "Изменить адрес",
	CmdQueue:    "Изменить очередь",
	CmdLanguage: "Изменить язык",
	CmdStart:    "Запустить / возобновить бота",
	CmdStop:     "Удалить мои данные",
	CmdHelp:     "Справка",

	BtnRefresh:   "🔄 Обновить",
	BtnAddress:   "📍 Адрес",
	BtnQueue:     "📍 Очередь",
	BtnAlertsOn:  "🔔 Со звуком",
	BtnAlertsOff: "🔕 Без звука",

	HelpDirectory: `<b>Бот графика отключений света ДТЭК (Киевская область)</b>

Показывает график отключений света для вашего адреса и сообщает, когда он меняется.

/schedule — показать график
/address — изменить адрес
/language — изменить язык
/start — запустить / возобновить
/stop — удалить мои данные
/help — эта справка

В чате всегда одно сообщение с графиком — последнее: когда график меняется, бот присылает новое (с уведомлением) и удаляет старое; в остальных случаях график тихо обновляется на месте. Кнопка 🔔/🔕 выключает звук для изменений.

Данные: dtek-krem.com.ua. Бот не является официальным сервисом ДТЭК.`,
	HelpQueues: `<b>Бот графика отключений света ДТЭК (Киевская область)</b>

Показывает график отключений света для вашей очереди и сообщает, когда он меняется.

/schedule — показать график
/address — изменить очередь (узнать очередь по адресу: ` + lookupLink + `сайт ДТЭК</a>)
/language — изменить язык
/start — запустить / возобновить
/stop — удалить мои данные
/help — эта справка

В чате всегда одно сообщение с графиком — последнее: когда график меняется, бот присылает новое (с уведомлением) и удаляет старое; в остальных случаях график тихо обновляется на месте. Кнопка 🔔/🔕 выключает звук для изменений.

Данные: графики ДТЭК (dtek-krem.com.ua) через зеркало сообщества на GitHub — возможны задержки. Бот не является официальным сервисом ДТЭК.`,
	GreetDirectory: "Привет! Я буду показывать график отключений света ДТЭК для вашего адреса.\nИзменить язык бота: /language",
	GreetQueues:    "Привет! Я буду показывать график отключений света ДТЭК для вашей очереди.\nИзменить язык бота: /language",
	UnknownCommand: "Неизвестная команда. См. /help.",
	NotSetUp:       "Бот ещё не настроен. Нажмите /start, чтобы настроить.",
	Stopped:        "Ваши данные удалены, сообщений больше не будет. Чтобы начать заново: /start.",

	ToastStart:         "Нажмите /start, чтобы начать.",
	ToastSetupFirst:    "Сначала настройте бота: /start.",
	ToastRefreshed:     "Обновлено",
	ToastRefreshFailed: "Не удалось обновить, попробуйте позже.",
	ToastAlertsOn:      "🔔 Уведомления об изменениях включены",
	ToastAlertsOff:     "🔕 Изменения графика будут приходить без звука",

	LanguagePrompt: "🌐 Выберите язык бота:",
	LanguageSet:    "✅ Язык бота: русский",

	AskCity:     "📍 Введите название вашего города или села на украинском (например, Біла Церква).",
	AskStreet:   "Введите название улицы на украинском (например, Шевченка).",
	AskHouse:    "Введите номер дома (например, 18 или 45А).",
	StaleButton: "Эта кнопка уже неактуальна.",
	NoneFits:    "Ничего не подходит",
	Manual: "⚠️ Сайт ДТЭК сейчас недоступен, поэтому найти адрес не получается.\n\n" +
		"Можно выбрать очередь вручную (она указана на сайте ДТЭК или в личном кабинете) — " +
		"график появится, как только будут данные. Или попробуйте позже: /address.",
	NoHouses: "⚠️ ДТЭК не вернул ни одного дома для этой улицы.\n\nМожно выбрать очередь вручную или попробовать другую улицу: /address.",
	QueuePick: "📍 Выберите свою очередь отключений.\n\n" +
		"Бот получает графики только по очередям, поэтому поиска по адресу нет. " +
		"Узнать свою очередь по адресу можно на сайте ДТЭК: " +
		lookupLink + "dtek-krem.com.ua/ua/shutdowns</a> (или в личном кабинете).\n\n" +
		"Нажмите кнопку с номером очереди или введите его (например, 3.2).",
	ChooseTown:         "Выберите населённый пункт:",
	ChooseStreet:       "Выберите улицу:",
	ChooseHouse:        "Выберите дом:",
	ChooseQueue:        "Выберите свою очередь:",
	ChooseQueueButtons: "Выберите очередь кнопками ниже:",
	HouseGone:          "Этого дома больше нет в списке.",
	NoQueueForHouse:    "⚠️ ДТЭК не указал очередь для этого дома. Выберите очередь вручную:",

	CityNotFound: func(q string) string {
		return "Не удалось найти населённый пункт «" + q + "». Попробуйте написать иначе."
	},
	StreetNotFound: func(q, city string) string {
		return "Не удалось найти улицу «" + q + "» в населённом пункте " + city + ". Попробуйте написать иначе."
	},
	HouseNotFound: func(q string) string {
		return "Дом «" + q + "» на этой улице не найден. Проверьте номер и попробуйте ещё раз."
	},
	TownTitle:    func(city string) string { return "Населённый пункт: <b>" + city + "</b>\n" },
	AddressTitle: func(addr string) string { return "Адрес: <b>" + addr + "</b>\n" },
	SelectedAddLater: func(q string) string {
		return "✅ Выбрано: <b>" + q + "</b>. Адрес можно добавить позже: /address."
	},
	SelectedChangeQueue: func(q string) string {
		return "✅ Выбрано: <b>" + q + "</b>. Изменить очередь: /address."
	},
	AddressSaved: func(addr, q string) string { return "✅ Адрес сохранён: <b>" + addr + "</b> · " + q },
}
