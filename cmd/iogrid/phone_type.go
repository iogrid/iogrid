package main

import (
	"context"
	"fmt"
	"math"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Typing. Android throws away a part of what is typed while nothing on the screen has the cursor, and says nothing: a space only gives a view the
// focus, and on the home screen the first letter opens the search, which misses the next ones. So the tool looks first whether something takes
// the letters, and says afterwards what the field has, and not what was sent.

// longestText is how much of a text the phone says.
const longestText = 300

// takes says whether something on the screen takes what is typed.
func (s *screen) takes() bool {
	if s.Cursor != nil {
		return *s.Cursor
	}
	return s.field() != nil // an older phone does not say it
}

// field is the one with the cursor.
func (s *screen) field() *thing {
	if i := slices.IndexFunc(s.Texts, func(t thing) bool { return t.Focus && t.Kind == "field" }); i >= 0 {
		return &s.Texts[i]
	}
	return nil
}

// empty says whether the field with the cursor has nothing in it. Then no key empties it: an app can take Delete there for what stands before the field,
// as the last one of the people whom a mail goes to. A phone from before says too little for that.
func (s *screen) empty() bool {
	f := s.field()
	return s.Cursor != nil && !s.failed("texts") && f != nil && !f.Secret && f.Text == ""
}

// same says whether it is the field of before, whatever stands in it now.
func (t *thing) same(before *thing) bool {
	return t.Hint == before.Hint && t.Name == before.Name && math.Abs(t.X-before.X) < 0.02
}

// hasCursor looks whether something takes the letters. If not, the fields of the screen are shown, and nothing is typed.
func (p *phoneTool) hasCursor(ctx context.Context, l *phoneLine, anyway bool) (*screen, error) {
	s, err := l.still(ctx, "texts")
	switch {
	case err != nil:
		return nil, err
	case anyway || !s.failed("texts") && s.takes():
		return s, nil
	case s.failed("texts"):
		return nil, refuse(exitPhone, "the app did not say this time whether a field has the cursor, so nothing was typed: try it again")
	}
	var fields []int
	for i, t := range s.Texts {
		if t.Kind == "field" && !t.Disabled {
			fields = append(fields, i)
		}
	}
	const none = "no field has the cursor, and Android would lose a part of the text, so nothing was typed: "
	if len(fields) == 0 {
		return nil, refuse(exitNotThere, none+"there is no field on the screen either. Tap what opens one (\"iogrid phone look %s\"); --anyway types all the same, for an app that takes keys without a field", l.pass.Phone)
	}
	if err := p.sees(l, func(now *lastLook) { now.Shown = numbered(s.Texts, fields) }); err != nil {
		return nil, err
	}
	fmt.Fprintln(p.out, foreign)
	for _, i := range fields {
		fmt.Fprintf(p.out, "%3d  %s\n", i+1, s.Texts[i])
	}
	return nil, refuse(exitNotThere, none+"tap a field first, one of these with --n NUMBER, and type again")
}

// writes types a text. Afterwards check says what became of it.
func (p *phoneTool) writes(ctx context.Context, l *phoneLine, text string, clear, anyway bool) (done string, check func(*screen) (string, error), err error) {
	done = fmt.Sprintf("sent %d characters", utf8.RuneCountInString(text))
	if !l.can("texts") {
		if clear {
			return "", nil, noClear()
		}
		done += ". An iPhone does not say whether a field took them: look at its picture"
		return done, nil, l.types(ctx, text)
	}
	before, err := p.hasCursor(ctx, l, anyway && !clear) // without a field an app may take Ctrl+A and Delete for all of its files
	if err != nil {
		return "", nil, err
	}
	if clear && !before.empty() {
		if before, err = p.empties(ctx, l, before); err != nil {
			return "", nil, err
		}
	}
	types := l.types
	if before.field() == nil {
		types = func(ctx context.Context, text string) error { return l.keys(ctx, text, before.App, anyway) }
	}
	return done, func(after *screen) (string, error) { return arrived(text, before, after, l.pass.Phone) }, types(ctx, text)
}

func noClear() error {
	return refuse(exitPhone, "an iPhone has no key that empties a field, so nothing was done: hold the field for a second (--hold 1s), tap Select All in the picture, and type")
}

// clears empties the field that has the cursor.
func (p *phoneTool) clears(ctx context.Context, l *phoneLine) (string, error) {
	if !l.can("texts") {
		return "", noClear()
	}
	s, err := p.hasCursor(ctx, l, false)
	if err != nil {
		return "", err
	}
	if s.empty() {
		return "the field is empty already", nil
	}
	if s, err = p.empties(ctx, l, s); err != nil {
		return "", err
	}
	if f := s.field(); f == nil || f.Secret {
		return "pressed clear. The field does not say whether it is empty: look at the picture", nil
	}
	return "emptied the field", nil
}

func (p *phoneTool) empties(ctx context.Context, l *phoneLine, s *screen) (*screen, error) {
	if s.Cursor == nil {
		return nil, refuse(exitPhone, "this phone was opened before the last update and cannot empty a field, so nothing was done: \"iogrid phone pause %s\", and open it again", l.pass.Phone)
	}
	if err := l.key(ctx, "clear"); err != nil {
		return nil, err
	}
	s, err := l.still(ctx, "texts")
	if err != nil {
		return nil, err
	}
	if f := s.field(); f != nil && f.Text != "" && !f.Secret {
		return nil, refuse(exitPhone, "the field was not emptied, and nothing was typed. It reads %s: hold it for a second (--hold 1s) and tap Select all, or press delete", onScreen(f.Text))
	}
	return s, nil
}

// arrived says what became of a text, by what the field says before and after it.
func arrived(text string, before, after *screen, phone string) (string, error) {
	n := utf8.RuneCountInString(text)
	was, is := before.field(), after.field()
	switch {
	case after.failed("texts"):
		return fmt.Sprintf("sent %d characters. The app did not say this time whether they are there: look at the screen", n), nil
	case is == nil:
		said := fmt.Sprintf("sent %d characters. No field with a cursor says whether they are there: look at the screen", n)
		if i := strings.IndexFunc(text, func(r rune) bool { return !hasKey(r) }); i >= 0 {
			r, _ := utf8.DecodeRuneInString(text[i:])
			said += fmt.Sprintf(". Android has no key for %q and pastes it, and an app without a text field may not take that", r)
		}
		return said, nil
	case is.Secret:
		return fmt.Sprintf("typed %d characters. It is a field for a password, which never says what is in it", n), nil
	case was != nil && !is.same(was):
		return fmt.Sprintf("typed %d characters, and the cursor is in another field now: look at the screen", n), nil
	}
	if was == nil {
		was = &thing{}
	}
	had, selected, has := utf8.RuneCountInString(was.Text), utf8.RuneCountInString(was.Selected), utf8.RuneCountInString(is.Text)
	switch {
	case max(has, had-selected+n) >= longestText:
		return fmt.Sprintf("sent %d characters. The phone says only the first %d of a field, so look whether all of them are there", n, longestText), nil
	case strings.Contains(is.Text, text) && has == had-selected+n,
		after.Cursor == nil && strings.Contains(printable(is.Text), printable(text)): // an older phone says it without its spaces
		return fmt.Sprintf("typed %d characters", n), nil
	case (onlyLetters(text) != "" || strings.Contains(visible(is.Text), visible(text))) && strings.Contains(onlyLetters(is.Text), onlyLetters(text)) &&
		len(onlyLetters(is.Text)) >= len(onlyLetters(was.Text))-len(onlyLetters(was.Selected))+len(onlyLetters(text)):
		return fmt.Sprintf("typed %d characters. The field reads %s now", n, onScreen(is.Text)), nil
	case strings.Contains(text, "\n"): // in a chat or a search an Enter sends what stood there
		return fmt.Sprintf("sent %d characters. The field reads %s now: an Enter in the text may have sent it, so look before you type it once more", n, onScreen(is.Text)), nil
	}
	return fmt.Sprintf("sent %d characters", n), refuse(exitPhone,
		"not all that was typed is in the field. It reads %s now: \"iogrid phone type %s\" with --clear empties it first", onScreen(is.Text), phone)
}

// onlyLetters is a text without what a field may put between them, as the spaces in the number of a card.
func onlyLetters(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, s)
}
