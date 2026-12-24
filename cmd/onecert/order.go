package main

import (
	"bytes"
	"context"
	"crypto/rsa"
	"crypto/x509"
	"encoding/asn1"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const (
	certificateFile = "certificate.cer" // as Apple's website gives it
	notesFile       = "apple-says.txt"
)

// thereBefore is how many certificates for distribution a team has to have before an order, not more
// and not less: this program is for one second certificate and no further one. Apple has only a few
// places, and one that is taken by mistake is free again only after a revoke. With this number a
// second start does no harm, also with another request, once Apple's list shows the first result.
//
// It is no option, because an option can be given wrong. Whoever needs another number changes it here,
// where others read the change.
const thereBefore = 1

// job is one run.
type job struct {
	*client
	request *request
	out     string
	say     func(string, ...any) // for a log: numbers, yes and no
}

// order looks, and with makeOne it sends the one order, if sum is that of the request.
func (p *program) order(ctx context.Context, file, out string, makeOne bool, sum string) error {
	if err := checkOut(out); err != nil {
		return wrongCall{err}
	}
	request, err := readRequest(file)
	if err != nil {
		return wrongCall{err}
	}
	if (makeOne || sum != "") && sum != request.sum { // the text does not say the right one: it is to be read in the look
		return wrongCall{errors.New("--sum is missing, or it is not the SHA-256 of the public key in this request. Make a look without it. Only if that prints the sum that the owner of the key has sent, order with it")}
	}
	key, err := readKey(p.getenv)
	if err != nil {
		return wrongCall{err}
	}
	// Before anything is made that could not be written down then.
	if err := writePrivate(out, ".try", nil); err != nil {
		return err
	}
	if err := os.Remove(filepath.Join(out, ".try")); err != nil {
		return errors.New("the folder of --out does not take files")
	}
	var order []byte
	if makeOne {
		order = request.order()
	}
	var notes strings.Builder // what is not for the log
	j := &job{request: request, out: out, say: p.say}
	j.client = newClient(p, key, order, func(text string) { notes.WriteString(text + "\n\n") })
	err = j.run(ctx)
	if notes.Len() > 0 {
		if err != nil { // the terminal may be closed, and then nobody has seen it
			notes.WriteString(err.Error() + "\n")
		}
		if noteErr := writePrivate(out, notesFile, []byte(notes.String())); noteErr != nil {
			if err == nil && makeOne {
				return unwritten{fmt.Errorf("the certificate is made and in %s, but %w", certificateFile, noteErr)}
			}
			return errors.Join(err, noteErr)
		}
		p.say("there is more to read, in " + notesFile + " in the folder of --out")
	}
	return err
}

func (j *job) run(ctx context.Context) error {
	if j.order == nil {
		j.say("dry run: yes, nothing is made at Apple")
	} else {
		j.say("dry run: no")
	}
	j.say("the signing request is as it has to be: yes")
	j.say("SHA-256 of its public key: %s", j.request.sum)
	all, err := j.certificates(ctx)
	if err != nil {
		return fmt.Errorf("nothing was made at Apple:\n%w", err)
	}
	j.note(byKind("Certificates of the team before this run", all))
	j.note("The team in them: " + teams(all))
	count := len(slices.DeleteFunc(slices.Clone(all), func(c certificate) bool { return !forDistribution(c) }))
	j.say("certificates for distribution at Apple: %d", count)
	same, err := j.withThisKey(all)
	if err != nil {
		return fmt.Errorf("nothing was made at Apple:\n%w", err)
	}
	j.say("a certificate with the key of this request is there: %s", yes(len(same) > 0))
	var no error // why this program orders none now
	switch {
	case len(same) > 0: // first, or nobody could finish a run whose answer was lost
		no = j.isThere(same)
	case count != thereBefore:
		no = fmt.Errorf("nothing was made at Apple:\nthe team has %d certificates for distribution, and this program orders one only for a team that has exactly %d. It is for one second certificate and no further one. Counted are the kinds that sign iPhone apps for others: Apple Distribution, iOS Distribution, and the one that Apple keeps for a team, also if they have ended", count, thereBefore)
	}
	if j.order == nil {
		j.say("this program would refuse --make now: %s", yes(no != nil))
	}
	if no != nil {
		return no
	}
	if j.order == nil {
		j.say("one more can be ordered, as far as this program can see. Whether a place is free, Apple says only when it gets the order.")
		return nil
	}
	// If nothing stands behind this, nobody knows. In the folder it also stops a second start with the same
	// folder. The account of the run takes its place there, unless somebody ends the program by force.
	const goes = "the order goes out now"
	if err := writePrivate(j.out, notesFile, []byte(goes+"\n")); err != nil {
		return fmt.Errorf("nothing was made at Apple:\n%w", err)
	}
	j.say(goes)
	return j.makeOne(ctx)
}

// isThere is for a request whose key has a certificate already. That is no reason to go on: it can
// be the one of an earlier run whose answer was lost, or somebody has taken an old key.
func (j *job) isThere(same []certificate) error {
	const what = "nothing was made at Apple:\na certificate with the key of this request is there already"
	if len(same) > 1 {
		return fmt.Errorf(what+", and not only one: %d. Nothing more is to be ordered. A person has to look at Apple's website (Certificates)", len(same))
	}
	if j.wrongIn(same[0]) != "" {
		return errors.New(what + ", and it is not one valid certificate for distribution. Make a new key and a new request")
	}
	if err := j.keep(same[0]); err != nil {
		return err
	}
	return errors.New(what + ", and it is now in " + certificateFile + ". If this request was ever ordered before, that is its certificate: the work is done, and nothing more is to be ordered. Only if it never was, the request has an old key: then make a new key and a new request")
}

// makeOne sends the order. Whatever comes back, there is no second one.
func (j *job) makeOne(ctx context.Context) error {
	made, err := j.send(ctx)
	if err == nil {
		wrong := j.wrongIn(*made)
		if wrong == "" {
			return j.written(*made)
		}
		j.saw("Apple's answer to the order", *made)
		err = errors.New("Apple says that it has made a certificate, but " + wrong)
	}
	if refused(err) {
		return fmt.Errorf("nothing was made at Apple:\n%w", err)
	}
	j.say("Apple's answer to the order is not clear. No second one is sent. This program only reads whether the certificate is there now")
	for n := 1; ; n++ {
		all, failed := j.certificates(ctx)
		var same []certificate
		if failed == nil {
			same, failed = j.withThisKey(all)
		}
		switch {
		case failed == nil && len(same) == 1 && j.wrongIn(same[0]) == "":
			return j.written(same[0])
		case failed == nil && len(same) > 0:
			return unsure{errors.New("something with the key of this request is at Apple now, and it is not one valid certificate for distribution")}
		case failed == nil && n < tries:
			failed = j.sleep(ctx, pause(n))
		case failed == nil:
			failed = errors.New("no certificate with the key of this request is there")
		}
		if failed != nil {
			return unsure{fmt.Errorf("%w. Then: %w", err, failed)}
		}
	}
}

// unsure ends a run after which a person has to look at Apple's website before anybody goes on.
type unsure struct{ error }

func (u unsure) Unwrap() error { return u.error }

func (u unsure) Error() string {
	return "nobody can say whether a certificate was made: " + u.error.Error() +
		". Look at Apple's website (Certificates) before this is started again. If one is there, a look with the same request writes it down"
}

// unwritten ends a run that has made a certificate and could not write a file. In a log with nothing but
// the exit code it must not look like a run that has made none.
type unwritten struct{ error }

func (u unwritten) Unwrap() error { return u.error }

// saw keeps what Apple has shown, for whoever has to find out why it was not enough.
func (j *job) saw(what string, c certificate) {
	a := c.Attributes
	j.note(fmt.Sprintf("%s: Apple's id %.80q, kind %.40q, valid until %s, content of %d bytes.", what, c.ID, a.CertificateType, day(a.ExpirationDate), len(a.CertificateContent)))
}

// written writes the new certificate down.
func (j *job) written(c certificate) error {
	j.say("certificates made: 1")
	if err := j.keep(c); err != nil {
		return unwritten{fmt.Errorf("the certificate is made, but %w. A look with the same request and another folder writes it down", err)}
	}
	j.say("it is in " + certificateFile + " in the folder of --out")
	return nil
}

func (j *job) keep(c certificate) error {
	a := c.Attributes
	j.note(fmt.Sprintf("The certificate in %s: Apple's id %.80q, serial number %.80q, valid until %s, of the team %s.", certificateFile, c.ID, a.SerialNumber, day(a.ExpirationDate), teams([]certificate{c})))
	return writePrivate(j.out, certificateFile, a.CertificateContent)
}

// wrongIn says what in a certificate is not as it was ordered, or nothing.
func (j *job) wrongIn(c certificate) string {
	found, err := x509.ParseCertificate(c.Attributes.CertificateContent)
	switch {
	case c.Attributes.CertificateType != distribution:
		return "it is of another kind"
	case err != nil:
		return "its content is none"
	case !j.request.key.Equal(found.PublicKey):
		return "it is for another key"
	case !found.NotAfter.After(j.now()):
		return "it has ended"
	}
	return ""
}

// withThisKey returns the certificates of the key of the request. One that cannot be read is no
// reason to go on: it could be one of them.
func (j *job) withThisKey(all []certificate) (same []certificate, err error) {
	for _, c := range all {
		its, err := holds(c.Attributes.CertificateContent, j.request.key)
		if err != nil {
			j.saw("This one", c)
			return nil, err
		}
		if its {
			same = append(same, c)
		}
	}
	return same, nil
}

// holds reports whether a certificate is for this key. It looks for the 256 bytes of the key itself:
// Go refuses some old certificates as a whole, and this list has all kinds.
func holds(content []byte, key *rsa.PublicKey) (bool, error) {
	var whole asn1.RawValue
	if rest, err := asn1.Unmarshal(content, &whole); err != nil || len(rest) > 0 || whole.Tag != asn1.TagSequence {
		return false, errors.New("one of the certificates comes without a content that can be read, so this program cannot know whether it has the key of this request")
	}
	return bytes.Contains(content, key.N.Bytes()), nil
}

// forDistribution reports whether a certificate signs iPhone apps for others, and so counts for
// thereBefore: these kinds seem to share the few places. Apple's documentation does not know
// DISTRIBUTION_MANAGED, but its lists have it: one that Apple keeps for the team. One that has ended
// counts as long as Apple shows it: then the program refuses once too often, and not once too little.
func forDistribution(c certificate) bool {
	return slices.Contains([]string{distribution, "IOS_DISTRIBUTION", "DISTRIBUTION_MANAGED"}, c.Attributes.CertificateType)
}

// byKind counts certificates, with what each is for and its last day. Nothing in it says which.
func byKind(what string, all []certificate) string {
	var lines []string
	for _, c := range all {
		lines = append(lines, fmt.Sprintf("\n  %.40q until %s", c.Attributes.CertificateType, day(c.Attributes.ExpirationDate)))
	}
	slices.Sort(lines)
	return fmt.Sprintf("%s: %d", what, len(all)) + strings.Join(lines, "")
}

// teams names the teams that Apple has written into certificates. The key for Apple decides at which
// team an order is, and nothing else here says it.
func teams(all []certificate) string {
	var found []string
	for _, c := range all {
		if its, err := x509.ParseCertificate(c.Attributes.CertificateContent); err == nil {
			found = append(found, its.Subject.OrganizationalUnit...)
		}
	}
	slices.Sort(found)
	return fmt.Sprintf("%.40q", slices.Compact(found))
}

func day(t appleTime) string { return t.UTC().Format(time.DateOnly) }

func yes(is bool) string {
	if is {
		return "yes"
	}
	return "no"
}
