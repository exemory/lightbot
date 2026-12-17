package bot

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"lightbot/internal/dtek"
	"lightbot/internal/i18n"
	"lightbot/internal/render"
	"lightbot/internal/schedule"
	"lightbot/internal/store"
)

// Address wizard: city -> street -> house, with a manual queue pick fallback
// when DTEK is unavailable. Without a Directory (mirror mode) the wizard is
// only the manual queue pick. State lives in User.Wizard so restarts keep it.
// Callback data is "w:<nonce>:<index>" ("x" = none fits, "m" = manual pick);
// the nonce identifies the current candidate list so stale buttons are ignored.

const cbWizardPrefix = "w:"

// AllGroups are the 12 DTEK queues offered for manual pick.
var AllGroups = []schedule.Group{
	"GPV1.1", "GPV1.2", "GPV2.1", "GPV2.2", "GPV3.1", "GPV3.2",
	"GPV4.1", "GPV4.2", "GPV5.1", "GPV5.2", "GPV6.1", "GPV6.2",
}

// QueueLookupURL is where users can look up their queue by address.
const QueueLookupURL = i18n.QueueLookupURL

func randomNonce() string {
	var b [4]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// startWizard begins (or restarts) address selection, or the queue pick
// when there is no address directory.
func (b *Bot) startWizard(ctx context.Context, chatID int64, editMsgID int) error {
	t := tr(ctx)
	if b.dir == nil {
		u, err := b.upsert(ctx, chatID, func(u *store.User) error {
			u.Wizard = &store.WizardState{Step: store.StepManualGroup, StartedAt: b.now()}
			return nil
		})
		if err != nil {
			return err
		}
		return b.offerLocked(ctx, &u, *u.Wizard, t.QueuePick, groupStrings(), editMsgID)
	}
	u, err := b.upsert(ctx, chatID, func(u *store.User) error {
		u.Wizard = &store.WizardState{Step: store.StepCity, StartedAt: b.now()}
		return nil
	})
	if err != nil {
		return err
	}
	return b.promptLocked(ctx, &u, *u.Wizard, t.AskCity, nil, editMsgID)
}

// promptLocked shows a wizard prompt (editing editMsgID if non-zero, else
// sending a new message) and persists the wizard state with its message ID.
func (b *Bot) promptLocked(ctx context.Context, u *store.User, w store.WizardState, text string, kb Keyboard, editMsgID int) error {
	msgID := editMsgID
	var err error
	if editMsgID != 0 {
		err = b.send.Edit(ctx, u.ChatID, editMsgID, text, kb)
		if errors.Is(err, ErrNotModified) {
			err = nil
		}
		if errors.Is(err, ErrMessageGone) {
			editMsgID = 0
		}
	}
	if editMsgID == 0 {
		msgID, err = b.send.Send(ctx, u.ChatID, text, kb, true)
	}
	if errors.Is(err, ErrBotBlocked) {
		return b.markBlockedLocked(u)
	}
	if err != nil {
		return fmt.Errorf("bot: wizard prompt: %w", err)
	}
	w.MsgID = msgID
	saved, err := b.store.Update(u.ChatID, func(s *store.User) error {
		s.Wizard = &w
		return nil
	})
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err == nil {
		*u = saved
	}
	return err
}

// offerLocked shows candidates as buttons with a fresh nonce.
func (b *Bot) offerLocked(ctx context.Context, u *store.User, w store.WizardState, text string, candidates []string, editMsgID int) error {
	w.Nonce = b.nonce()
	w.Candidates = candidates
	var kb Keyboard
	if w.Step == store.StepManualGroup {
		var row []Button
		for i, c := range candidates {
			row = append(row, Button{Text: schedule.Group(c).Short(), Data: cbWizard(w.Nonce, strconv.Itoa(i))})
			if len(row) == 4 {
				kb = append(kb, row)
				row = nil
			}
		}
		if len(row) > 0 {
			kb = append(kb, row)
		}
	} else {
		for i, c := range candidates {
			kb = append(kb, []Button{{Text: c, Data: cbWizard(w.Nonce, strconv.Itoa(i))}})
		}
		kb = append(kb, []Button{{Text: tr(ctx).NoneFits, Data: cbWizard(w.Nonce, "x")}})
	}
	return b.promptLocked(ctx, u, w, text, kb, editMsgID)
}

func cbWizard(nonce, idx string) string { return cbWizardPrefix + nonce + ":" + idx }

// wizardText handles free text typed during the wizard.
func (b *Bot) wizardText(ctx context.Context, u store.User, text string) error {
	t := tr(ctx)
	w := *u.Wizard
	if b.dir == nil && w.Step != store.StepManualGroup {
		return b.startWizard(ctx, u.ChatID, 0) // address step persisted in dtek mode
	}
	switch w.Step {
	case store.StepCity:
		cities, err := b.dir.Cities(ctx)
		if err != nil {
			return b.unavailableLocked(ctx, &u, err, 0)
		}
		matches, exact := Match(text, cities, NormalizeName)
		switch {
		case len(matches) == 0:
			return b.replyLocked(ctx, &u, t.CityNotFound(render.Escape(text)))
		case exact == 1 || len(matches) == 1:
			return b.chooseCityLocked(ctx, &u, matches[0], 0)
		}
		return b.offerLocked(ctx, &u, w, t.ChooseTown, head(matches), 0)

	case store.StepStreet:
		streets, err := b.dir.Streets(ctx, w.City)
		if err != nil {
			return b.unavailableLocked(ctx, &u, err, 0)
		}
		matches, exact := Match(text, streets, NormalizeName)
		switch {
		case len(matches) == 0:
			return b.replyLocked(ctx, &u, t.StreetNotFound(render.Escape(text), render.Escape(w.City)))
		case exact == 1 || len(matches) == 1:
			return b.chooseStreetLocked(ctx, &u, matches[0], 0)
		}
		return b.offerLocked(ctx, &u, w, t.ChooseStreet, head(matches), 0)

	case store.StepHouse:
		houses, err := b.dir.Houses(ctx, w.City, w.Street)
		if err != nil {
			return b.unavailableLocked(ctx, &u, err, 0)
		}
		matches, exact := MatchHouse(text, houseNumbers(houses))
		switch {
		case len(matches) == 0:
			return b.replyLocked(ctx, &u, t.HouseNotFound(render.Escape(text)))
		case exact == 1 || len(matches) == 1:
			return b.completeHouseLocked(ctx, &u, houses[matches[0]], 0)
		}
		return b.offerLocked(ctx, &u, w, t.ChooseHouse, head(matches), 0)

	case store.StepManualGroup:
		if g, ok := parseGroup(text); ok {
			return b.completeLocked(ctx, &u, schedule.Address{}, []schedule.Group{g}, schedule.Outage{}, 0)
		}
		return b.offerLocked(ctx, &u, w, t.ChooseQueueButtons, groupStrings(), 0)
	}
	return b.startWizard(ctx, u.ChatID, 0)
}

// wizardCallback handles a wizard button press.
func (b *Bot) wizardCallback(ctx context.Context, chatID int64, cbID, data string) error {
	t := tr(ctx)
	parts := strings.SplitN(strings.TrimPrefix(data, cbWizardPrefix), ":", 2)
	u, ok, err := b.store.Get(chatID)
	if err != nil {
		return err
	}
	if !ok || u.Wizard == nil || len(parts) != 2 || parts[0] != u.Wizard.Nonce || u.Wizard.Nonce == "" {
		return b.send.AnswerCallback(ctx, cbID, t.StaleButton)
	}
	if err := b.send.AnswerCallback(ctx, cbID, ""); err != nil {
		b.log.Debug("answer callback", "err", err)
	}
	w := *u.Wizard
	msgID := w.MsgID
	if b.dir == nil && w.Step != store.StepManualGroup {
		return b.startWizard(ctx, chatID, msgID) // address step persisted in dtek mode
	}
	switch parts[1] {
	case "x": // nothing fits: ask again for the same step
		w.Nonce, w.Candidates = "", nil
		return b.promptLocked(ctx, &u, w, askText(t, w.Step), nil, msgID)
	case "m":
		return b.manualLocked(ctx, &u, t.ChooseQueue, msgID)
	}
	i, err := strconv.Atoi(parts[1])
	if err != nil || i < 0 || i >= len(w.Candidates) {
		return nil
	}
	choice := w.Candidates[i]
	switch w.Step {
	case store.StepCity:
		return b.chooseCityLocked(ctx, &u, choice, msgID)
	case store.StepStreet:
		return b.chooseStreetLocked(ctx, &u, choice, msgID)
	case store.StepHouse:
		houses, err := b.dir.Houses(ctx, w.City, w.Street)
		if err != nil {
			return b.unavailableLocked(ctx, &u, err, msgID)
		}
		h, ok := houses[choice]
		if !ok {
			return b.promptLocked(ctx, &u, store.WizardState{Step: store.StepHouse, City: w.City, Street: w.Street, StartedAt: w.StartedAt},
				t.HouseGone+" "+t.AskHouse, nil, msgID)
		}
		return b.completeHouseLocked(ctx, &u, h, msgID)
	case store.StepManualGroup:
		return b.completeLocked(ctx, &u, schedule.Address{}, []schedule.Group{schedule.Group(choice)}, schedule.Outage{}, msgID)
	}
	return nil
}

func askText(t *i18n.Catalog, step store.WizardStep) string {
	switch step {
	case store.StepStreet:
		return t.AskStreet
	case store.StepHouse:
		return t.AskHouse
	case store.StepManualGroup:
		return t.ChooseQueue
	}
	return t.AskCity
}

func (b *Bot) chooseCityLocked(ctx context.Context, u *store.User, city string, editMsgID int) error {
	streets, err := b.dir.Streets(ctx, city)
	if err != nil {
		return b.unavailableLocked(ctx, u, err, editMsgID)
	}
	w := store.WizardState{Step: store.StepStreet, City: city, StartedAt: u.Wizard.StartedAt}
	if len(streets) == 1 {
		return b.chooseStreetWith(ctx, u, w, streets[0], editMsgID)
	}
	t := tr(ctx)
	title := t.TownTitle(render.Escape(city))
	if len(streets) > 0 && len(streets) <= MaxCandidates {
		return b.offerLocked(ctx, u, w, title+t.ChooseStreet, streets, editMsgID)
	}
	return b.promptLocked(ctx, u, w, title+t.AskStreet, nil, editMsgID)
}

func (b *Bot) chooseStreetLocked(ctx context.Context, u *store.User, street string, editMsgID int) error {
	w := store.WizardState{Step: store.StepStreet, City: u.Wizard.City, StartedAt: u.Wizard.StartedAt}
	return b.chooseStreetWith(ctx, u, w, street, editMsgID)
}

func (b *Bot) chooseStreetWith(ctx context.Context, u *store.User, w store.WizardState, street string, editMsgID int) error {
	t := tr(ctx)
	houses, err := b.dir.Houses(ctx, w.City, street)
	if errors.Is(err, dtek.ErrNotFound) {
		u.Wizard = &w
		return b.manualLocked(ctx, u, t.NoHouses, editMsgID)
	}
	if err != nil {
		return b.unavailableLocked(ctx, u, err, editMsgID)
	}
	w.Step, w.Street = store.StepHouse, street
	title := t.AddressTitle(render.Escape(w.City + ", " + street))
	nums := houseNumbers(houses)
	if len(nums) == 1 {
		return b.completeHouseLocked(ctx, u, houses[nums[0]], editMsgID, w)
	}
	if len(nums) <= MaxCandidates {
		return b.offerLocked(ctx, u, w, title+t.ChooseHouse, nums, editMsgID)
	}
	return b.promptLocked(ctx, u, w, title+t.AskHouse, nil, editMsgID)
}

// completeHouseLocked saves the chosen house. The wizard state providing city
// and street is u.Wizard unless given explicitly.
func (b *Bot) completeHouseLocked(ctx context.Context, u *store.User, h schedule.House, editMsgID int, ws ...store.WizardState) error {
	w := *u.Wizard
	if len(ws) > 0 {
		w = ws[0]
	}
	if len(h.Groups) == 0 {
		u.Wizard = &w
		return b.manualLocked(ctx, u, tr(ctx).NoQueueForHouse, editMsgID)
	}
	addr := schedule.Address{City: w.City, Street: w.Street, House: h.Number}
	return b.completeLocked(ctx, u, addr, h.Groups, h.Current, editMsgID)
}

// completeLocked saves address and groups, confirms and posts the live message.
func (b *Bot) completeLocked(ctx context.Context, u *store.User, addr schedule.Address, groups []schedule.Group, outage schedule.Outage, editMsgID int) error {
	saved, err := b.store.Update(u.ChatID, func(s *store.User) error {
		s.Address = addr
		s.Groups = groups
		s.Outage = outage
		s.Wizard = nil
		unblock(s)
		return nil
	})
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	*u = saved
	t, l := tr(ctx), ctxLang(ctx)
	var text string
	if addr.IsZero() {
		text = t.SelectedAddLater(render.QueueLabel(l, groups))
		if b.dir == nil {
			text = t.SelectedChangeQueue(render.QueueLabel(l, groups))
		}
	} else {
		text = t.AddressSaved(render.Escape(addr.City+", "+addr.Street+", "+addr.House), render.QueueLabel(l, groups))
	}
	if editMsgID != 0 {
		err = b.send.Edit(ctx, u.ChatID, editMsgID, text, nil)
	}
	if editMsgID == 0 || errors.Is(err, ErrMessageGone) {
		_, err = b.send.Send(ctx, u.ChatID, text, nil, true)
	}
	if errors.Is(err, ErrBotBlocked) {
		return b.markBlockedLocked(u)
	}
	if err != nil && !errors.Is(err, ErrNotModified) {
		b.log.Warn("wizard confirmation failed", "chat", u.ChatID, "err", err)
	}
	return b.repostLocked(ctx, u)
}

// unavailableLocked reports DTEK trouble during the wizard and offers the
// manual queue pick.
func (b *Bot) unavailableLocked(ctx context.Context, u *store.User, cause error, editMsgID int) error {
	b.log.Warn("dtek unavailable during wizard", "chat", u.ChatID, "err", cause)
	return b.manualLocked(ctx, u, tr(ctx).Manual, editMsgID)
}

func (b *Bot) manualLocked(ctx context.Context, u *store.User, text string, editMsgID int) error {
	w := store.WizardState{Step: store.StepManualGroup}
	if u.Wizard != nil {
		w.City, w.Street, w.StartedAt = u.Wizard.City, u.Wizard.Street, u.Wizard.StartedAt
	}
	return b.offerLocked(ctx, u, w, text, groupStrings(), editMsgID)
}

// replyLocked sends a plain wizard hint without changing the state.
func (b *Bot) replyLocked(ctx context.Context, u *store.User, text string) error {
	_, err := b.send.Send(ctx, u.ChatID, text, nil, true)
	if errors.Is(err, ErrBotBlocked) {
		return b.markBlockedLocked(u)
	}
	return err
}

func head(s []string) []string {
	if len(s) > MaxCandidates {
		return s[:MaxCandidates]
	}
	return s
}

func houseNumbers(h map[string]schedule.House) []string {
	out := make([]string, 0, len(h))
	for n := range h {
		out = append(out, n)
	}
	sort.SliceStable(out, func(i, j int) bool { return houseLess(out[i], out[j]) })
	return out
}

func groupStrings() []string {
	out := make([]string, len(AllGroups))
	for i, g := range AllGroups {
		out[i] = string(g)
	}
	return out
}

// queuePrefixes are the words for "queue" accepted before a typed queue
// number in every UI language (uppercase): uk, en, ru.
var queuePrefixes = []string{"ЧЕРГА", "QUEUE", "ОЧЕРЕДЬ"}

// parseGroup accepts "1.1", "GPV1.1", "1,1" and the number after "черга",
// "queue" or "очередь" (any case), whatever the UI language.
func parseGroup(s string) (schedule.Group, bool) {
	s = strings.ToUpper(strings.TrimSpace(s))
	s = strings.ReplaceAll(s, ",", ".")
	for _, p := range queuePrefixes {
		if rest, ok := strings.CutPrefix(s, p); ok {
			s = strings.TrimSpace(rest)
			break
		}
	}
	s = strings.TrimPrefix(s, "GPV")
	for _, g := range AllGroups {
		if g.Short() == s {
			return g, true
		}
	}
	return "", false
}
