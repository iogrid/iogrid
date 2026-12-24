package main

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// A phone that has just started works for itself: it looks for faces in the sample photos, asks for
// news and trains Siri. That took three of the four processors of the machine for minutes. The
// services below do that, and an app of a visitor asks for none of them.
//
// The list is LEAN_LABELS of tapflow, which has it from simslim (both MIT, THIRD_PARTY.md). It leaves
// alone what an app uses through a framework: push, StoreKit, Sign in with Apple, the photo picker,
// HealthKit, widgets, dictation, Wallet, maps, contacts and calendars.
var notNeeded = strings.Fields(`
	Maps.geocorrectiond Maps.mapspushd Maps.mapssyncd Safari.passwordbreachd SafariBookmarksSyncAgent ScreenTimeAgent
	ScreenTimeSettingsAgent SecureBackupDaemon TrustedPeersHelper WebBookmarks.webbookmarksd activityawardsd
	activitysharingd announced ap.adprivacyd ap.promotedcontentd appleaccounttransparencyd appleidsetupd
	appstorecomponentsd askpermissiond asktod assetsubscriptiond assistant_cdmd assistant_service assistantd avatarsd
	businessservicesd carkitd cdpd cloudphotod cloudsettingssyncagent communicationtrustd companiond coreidvd
	diagnosticextensionsd facetimemessagestored familycircled familynotification feedbackd findmy.findmylocated finhealthd
	fitcore fitcore.session fitnesscoachingd fitnessintelligenced followupd geoanalyticsd healthappd healthcontentd
	healtheventsd healthrecordsd homed homeeventsd icloudmailagent icloudsubscriptionoptimizerd identityservicesd ids_simd
	imautomatichistorydeletionagent imcore.imtransferagent imdpersistence.IMDPersistenceAgent intelligencecontextd
	intelligenceflowd intelligenceplatformd intelligencetasksd itunescloudd knowledgeconstructiond
	managedconfiguration.passcodenagd maps.destinationd mediaanalysisd mediaanalysisd.service mediastream.mstreamd musicd navd
	newsd parsec-fbf parsecd photoanalysisd photosface proactiveeventtrackerd protectedcloudstorage.protectedcloudkeysyncing
	purplebuddy.budd rapportd rtcreportingd safarifetcherd securityuploadd siri.acousticsignature siriactionsd siriinferenced
	siriknowledged sociallayerd sosd speechmodeltrainingd stickersd tipsd triald tvremoted videosubscriptionsd voicebankingd wcd`)

var launchdFolder = "/private/var/tmp" // another one in tests

// services is the file in which the launchd of a simulated phone keeps what is switched off. It reads
// it when the phone starts, also for the first time.
func services(udid string) string {
	return filepath.Join(launchdFolder, "com.apple.CoreSimulator.SimDevice."+udid, "disabled.plist")
}

var (
	oneList  = regexp.MustCompile(`(?s)<plist[^>]*>\s*<dict(?:/>|>(.*)</dict>)\s*</plist>\s*$`)
	oneEntry = regexp.MustCompile(`^\s*<key>([^<&]*)</key>\s*<(true|false)/>`)
)

// quieten switches the services off that no app needs. What is in the file already stays as it is.
// The phone must not run.
func quieten(file string) error {
	off := map[string]bool{}
	raw, err := os.ReadFile(file)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err == nil {
		list := oneList.FindSubmatch(raw)
		if list == nil {
			return fmt.Errorf("%s is no list of services", filepath.Base(file))
		}
		rest := list[1]
		for {
			entry := oneEntry.FindSubmatch(rest)
			if entry == nil {
				break
			}
			off[string(entry[1])] = string(entry[2]) == "true"
			rest = rest[len(entry[0]):]
		}
		if len(strings.TrimSpace(string(rest))) > 0 {
			return fmt.Errorf("%s has more in it than services", filepath.Base(file))
		}
	}
	for _, name := range notNeeded {
		if _, known := off["com.apple."+name]; !known {
			off["com.apple."+name] = true
		}
	}
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
`)
	for _, name := range slices.Sorted(maps.Keys(off)) {
		fmt.Fprintf(&b, "\t<key>%s</key>\n\t<%v/>\n", name, off[name])
	}
	b.WriteString("</dict>\n</plist>\n")
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return err
	}
	return os.WriteFile(file, []byte(b.String()), 0o644)
}
