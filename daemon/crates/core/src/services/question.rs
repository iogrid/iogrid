//! The question that comes by itself, once: may this Mac do AI work for ioGrid?
//!
//! The menu bar app looks now and then whether there is something to ask ([`crate::control::Ask::Question`]), shows
//! the window and passes on what the person presses. Whether it is asked, every word, and what an answer does are
//! decided here. A yes is the switch on the page, and needs the same right. After an answer, and when the owner has
//! moved that switch in whatever way, it is not asked again until this Mac goes to another account
//! ([`DaemonConfig::asked_about_models`]). No server of ours has a part in it.

use iogrid_ui_bridge::services::What;
use iogrid_workload_ios::Looks;
use serde::{Deserialize, Serialize};

use super::{why_no_models, Services};
use crate::{run_ai, status, DaemonConfig};

/// The item in the menu that opens the page with the switch, as `main.swift` of the menu bar app has it.
const ITEM: &str = "What this Mac does…";
/// For an answer that comes after another one.
const NOT_ASKED: &str =
    "Somebody has answered this at this Mac already. What it does you choose yourself: click the \
    ioGrid icon at the top of the screen.";

/// A window of the menu bar app.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub(crate) struct Window {
    title: String,
    words: String,
    /// On our website, for a button that opens it.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    page: Option<String>,
}

impl Services {
    /// What the person at this Mac is asked now. `None`: nothing.
    pub(crate) async fn question(&self) -> Option<Window> {
        let config = DaemonConfig::read(&self.state_dir).ok()?;
        if self.has_said_no(&config) {
            // There may be room for it by now.
            let _ = self.connector.was_asked().await;
            return None;
        }
        if config.asked_about_models || !status::is_paired(&config) {
            return None;
        }
        let looks = self.looks(&config).await;
        // Its owner can make room, and then it is asked.
        let needs = run_ai::stays_free_gb(&config) + u64::from(run_ai::disk_gb(looks.memory_gb));
        let has_room = looks.free_gb.is_some_and(|free| free >= needs);
        (has_room && why_no_models(&looks).is_none()).then(|| may_it(&config, &looks))
    }

    /// What the person has pressed. After a yes there is one more window. `installed`: as for a click on the page.
    pub(crate) async fn answer(
        &self,
        yes: bool,
        installed: bool,
    ) -> Result<Option<Window>, String> {
        // Else a yes that has looked already passes a no that is stored in that moment.
        let _one = self.one_answer.lock().await;
        if !yes {
            // First of all, for on a full disk nothing is stored.
            *self.said_no.lock() = DaemonConfig::read(&self.state_dir)
                .ok()
                .map(|config| config.provider_id);
            self.connector.was_asked().await?;
            return Ok(None);
        }
        let config = DaemonConfig::read(&self.state_dir).map_err(|e| format!("{e:#}"))?;
        // A yes in the window of somebody else counts no more after the first no.
        let has_said_no = config.asked_about_models || self.has_said_no(&config);
        let is_asked = config.programs || !has_said_no;
        if !is_asked || !status::is_paired(&config) {
            return Err(NOT_ASKED.into());
        }
        let looks = self.looks(&config).await;
        self.does(What::Models { on: true }, &looks, installed)
            .await?;
        Ok(Some(it_is_on(&config, &looks)))
    }

    /// Whether somebody has said no since this program has started, stored or not. With another account this is the
    /// machine of somebody else, who has said nothing yet.
    fn has_said_no(&self, config: &DaemonConfig) -> bool {
        self.said_no.lock().as_ref() == Some(&config.provider_id)
    }

    pub(super) async fn looks(&self, config: &DaemonConfig) -> Looks {
        #[cfg(test)]
        if let Some(looks) = self.made_up.lock().clone() {
            return looks;
        }
        config.ios_settings().looks().await
    }
}

fn may_it(config: &DaemonConfig, looks: &Looks) -> Window {
    let (gb, free) = (
        run_ai::disk_gb(looks.memory_gb),
        run_ai::stays_free_gb(config),
    );
    let words = [
        "With a yes, ioGrid's own AI models work on the graphics chip of this Mac: they write down speech and read \
         texts aloud for customers of ioGrid. Programs of other people are not part of it."
            .into(),
        // Nothing looks at the disk again once they are here.
        format!(
            "They take about {gb} GB of this Mac's disk. They are fetched only if {free} GB stay free after that. \
             Once they are here, they stay also when the disk gets fuller."
        ),
        "A customer's sound or text is worked on here and not kept. macOS locks the models in: they cannot open \
         your files."
            .into(),
        "They also work while you use this Mac. They stop by themselves while it runs on its battery, while it \
         needs its memory for itself, and while a build or a phone runs on it."
            .into(),
        format!(
            "You can switch it off at any time: click the ioGrid icon at the top of the screen, then “{ITEM}”. \
             Then the models are deleted."
        ),
    ];
    Window {
        title: "May this Mac do AI work for ioGrid?".into(),
        words: words.join("\n\n"),
        page: None,
    }
}

/// Without a yes to the terms that name AI no customer's sound or text comes here (docs/adr/0019, 14), and none to a
/// Mac that ioGrid has not checked. This Mac is not told how it is with either, so the window names what the page of
/// this Mac can show (`terms.tsx` and `look.tsx` of the website): one button before the first answer, another one after
/// a no, and a third one where he agrees by asking for the check. It says nothing about what he has done.
fn it_is_on(config: &DaemonConfig, looks: &Looks) -> Window {
    let gb = run_ai::disk_gb(looks.memory_gb);
    let account = match config.account.as_str() {
        "" => String::new(),
        account => format!(" ({account})"),
    };
    let words = [
        format!(
            "This Mac now fetches ioGrid's AI models by itself, about {gb} GB, and then measures how fast it is \
             with them. Leave it awake and on its charger until then: on its battery it waits."
        ),
        format!(
            "Two things come before the first customer: your account{account} agrees to the new terms for owners, \
             and ioGrid checks this Mac. The button opens the page of this Mac on iogrid.org. What is still missing \
             stands there as one of these buttons: “I agree”, “Ask us to look”, or at the end of the page “Agree to \
             the new terms”. If none of them is there, that page needs nothing from you now."
        ),
    ];
    let website = config.web_url.trim_end_matches('/');
    Window {
        title: "Thank you. AI work is switched on.".into(),
        words: words.join("\n\n"),
        page: Some(format!("{website}/macs/{}", config.provider_id)),
    }
}

#[cfg(test)]
mod tests {
    use super::super::tests::{looks, pair, until, Person};
    use super::*;
    use crate::control::tests::Service;
    use serde_json::{json, Value};

    fn a_mac(memory_gb: u64, free_gb: u64) -> Looks {
        Looks {
            memory_gb,
            free_gb: Some(free_gb),
            ..looks()
        }
    }

    /// Somebody's Mac in his account.
    fn mac(by_me: bool) -> Service {
        let service = Service::new(by_me);
        pair(&service);
        is_a(&service, a_mac(16, 200));
        service
    }

    fn is_a(service: &Service, looks: Looks) {
        *service.services.made_up.lock() = Some(looks);
    }

    fn config(service: &Service) -> DaemonConfig {
        DaemonConfig::read(service.dir.path()).unwrap()
    }

    /// The two lines of the menu bar app, and the one that it hears.
    async fn asks(service: &Service) -> Value {
        serde_json::from_str(&service.raw("{\"cmd\":\"question\"}\n").await).unwrap()
    }

    async fn presses(service: &Service, yes: bool) -> Value {
        let line = format!("{{\"cmd\":\"question\",\"yes\":{yes}}}\n");
        serde_json::from_str(&service.raw(&line).await).unwrap()
    }

    fn nothing() -> Value {
        json!({"ok": true})
    }

    fn is_asked(answer: &Value) -> bool {
        answer["window"]["title"] == "May this Mac do AI work for ioGrid?"
    }

    #[tokio::test]
    async fn it_is_asked_until_there_is_an_answer_and_never_after_a_no() {
        let service = Service::new(true);
        is_a(&service, a_mac(16, 200));
        assert_eq!(asks(&service).await, nothing(), "it is in no account");
        pair(&service);
        let first = asks(&service).await;
        assert!(is_asked(&first) && first["ok"] == true, "{first}");
        // The app may have ended before the person has seen it.
        assert_eq!(asks(&service).await, first);
        assert!(!config(&service).programs, "nobody has said yes");

        assert_eq!(presses(&service, false).await, nothing());
        assert_eq!(asks(&service).await, nothing());
        assert!(!config(&service).programs && !service.services.renewal.is_due());
        // Another start, and that of a new version: both read what is in the folder.
        let service = service.starts_again();
        is_a(&service, a_mac(16, 200));
        assert_eq!(asks(&service).await, nothing());
        // Somebody else at this Mac may still have the window open.
        let late = presses(&service, true).await;
        assert_eq!(
            (&late["ok"], &late["error"]),
            (&json!(false), &json!(NOT_ASKED))
        );
        assert!(!config(&service).programs);
    }

    #[tokio::test]
    async fn a_yes_is_the_switch_on_the_page() {
        let by_page = mac(true);
        let person = Person::opens(&by_page).await;
        person.clicks(&by_page, What::Models { on: true }).await;
        let by_question = mac(true);
        let next = presses(&by_question, true).await;
        let stored = |service: &Service| {
            let mut config = config(service);
            config.state_dir = "/".into();
            toml::to_string(&config).unwrap()
        };
        assert!(config(&by_question).programs);
        assert_eq!(stored(&by_question), stored(&by_page));
        for service in [&by_page, &by_question] {
            until(|| service.services.renewal.is_due()).await;
        }
        assert_eq!(next["window"]["page"], "https://iogrid.org/macs/p1");
        assert_eq!(asks(&by_question).await, nothing());
        // Once more, or a no in the window of somebody else, changes nothing.
        assert_eq!(presses(&by_question, true).await, next);
        assert_eq!(presses(&by_question, false).await, nothing());
        assert!(config(&by_question).programs);
    }

    /// On a full disk a no counts all the same, and it is stored as soon as there is room.
    #[tokio::test]
    async fn a_no_that_cannot_be_stored_counts() {
        use std::{fs, os::unix::fs::PermissionsExt};
        let may = |service: &Service, mode| {
            fs::set_permissions(service.dir.path(), fs::Permissions::from_mode(mode)).unwrap();
        };
        let service = mac(true);
        may(&service, 0o500);
        let no = presses(&service, false).await;
        let why = no["error"].as_str().unwrap();
        assert!(why.contains("could not store"), "{why}");
        // Neither the next look nor a yes in the window of somebody else goes behind it.
        assert_eq!(asks(&service).await, nothing());
        assert_eq!(presses(&service, true).await["error"], NOT_ASKED);
        assert!(!config(&service).asked_about_models && !config(&service).programs);
        may(&service, 0o700);
        assert_eq!(asks(&service).await, nothing());
        assert!(config(&service).asked_about_models);

        // It is no answer of whoever has this Mac after him.
        let service = mac(true);
        may(&service, 0o500);
        presses(&service, false).await;
        may(&service, 0o700);
        let mut next = config(&service);
        next.provider_id = "p2".into();
        next.save().unwrap();
        assert!(is_asked(&asks(&service).await));
    }

    /// Two people have the window open, and the no of the first one is not stored yet.
    #[tokio::test]
    async fn a_yes_that_is_on_its_way_does_not_pass_a_no() {
        let service = std::sync::Arc::new(mac(true));
        let busy = service.services.connector.is_busy().await;
        let presses = |yes| {
            let service = service.clone();
            tokio::spawn(async move { presses(&service, yes).await })
        };
        let a_while = || tokio::time::sleep(std::time::Duration::from_millis(300));
        let no = presses(false);
        a_while().await;
        let yes = presses(true);
        a_while().await;
        drop(busy);
        assert_eq!(no.await.unwrap(), nothing());
        assert_eq!(yes.await.unwrap()["error"], NOT_ASKED);
        assert!(!config(&service).programs);
    }

    /// Whoever has moved the switch himself is not asked, however he did it: `iogridd configure` says so too.
    #[tokio::test]
    async fn who_has_chosen_before_is_not_asked() {
        let service = mac(true);
        let person = Person::opens(&service).await;
        for on in [true, false] {
            person.clicks(&service, What::Models { on }).await.unwrap();
            assert_eq!(asks(&service).await, nothing(), "{on}");
        }
        // A version before this one has kept only that it is on.
        let service = mac(true);
        let mut before = config(&service);
        before.programs = true;
        before.asked_about_models = false;
        before.save().unwrap();
        assert_eq!(asks(&service).await, nothing());
    }

    #[tokio::test]
    async fn nobody_is_asked_who_may_not_say_yes() {
        let service = mac(false);
        for answer in [
            asks(&service).await,
            presses(&service, true).await,
            presses(&service, false).await,
        ] {
            assert_eq!(answer["ok"], false);
            assert!(answer["window"].is_null(), "{answer}");
            let why = answer["error"].as_str().unwrap();
            assert!(why.contains("only an administrator"), "{why}");
        }
        let config = config(&service);
        assert!(!config.programs && !config.asked_about_models);

        // Another administrator has this switch on the page too.
        let out = std::process::Command::new("/usr/bin/id").arg("-g").output();
        let group = String::from_utf8(out.unwrap().stdout).unwrap();
        let service = Service::with(false, group.trim().parse().unwrap());
        pair(&service);
        is_a(&service, a_mac(16, 200));
        assert!(is_asked(&asks(&service).await));
    }

    #[tokio::test]
    async fn only_a_mac_that_can_is_asked_and_one_that_got_room_later() {
        let service = mac(true);
        for (cannot, looks) in [
            (
                "Intel",
                Looks {
                    apple_chip: false,
                    ..a_mac(16, 200)
                },
            ),
            ("too small", a_mac(7, 200)),
            (
                "too old",
                Looks {
                    macos: 14,
                    ..a_mac(16, 200)
                },
            ),
            (
                "no word about the disk",
                Looks {
                    free_gb: None,
                    ..a_mac(16, 200)
                },
            ),
            ("full", a_mac(16, 44)),
            ("full", a_mac(8, 41)),
        ] {
            is_a(&service, looks);
            assert_eq!(asks(&service).await, nothing(), "{cannot}");
        }
        for looks in [a_mac(8, 42), a_mac(16, 45)] {
            is_a(&service, looks);
            assert!(is_asked(&asks(&service).await));
        }
        // The owner has said how much stays free, for all that runs here.
        let mut less = config(&service);
        less.ios_min_free_gb = 36;
        less.save().unwrap();
        is_a(&service, a_mac(16, 41));
        let words = asks(&service).await["window"]["words"].to_string();
        assert!(words.contains("only if 36 GB stay free after"), "{words}");

        // For the builds he may say less than what the models leave in any case.
        less.ios_min_free_gb = 0;
        less.save().unwrap();
        is_a(&service, a_mac(16, 19));
        assert_eq!(asks(&service).await, nothing());
        is_a(&service, a_mac(16, 20));
        let words = asks(&service).await["window"]["words"].to_string();
        assert!(words.contains("15 GB stay free"), "{words}");

        // What this is on Linux.
        *service.services.made_up.lock() = None;
        if cfg!(target_os = "linux") {
            assert_eq!(asks(&service).await, nothing());
        }
    }

    /// Each word that a person reads.
    #[tokio::test]
    async fn the_words_of_both_windows() {
        let service = mac(true);
        for (memory, gb) in [(8, 2), (16, 5)] {
            is_a(&service, a_mac(memory, 200));
            let window = asks(&service).await["window"].clone();
            let words = format!(
                "With a yes, ioGrid's own AI models work on the graphics chip of this Mac: they write down speech \
                 and read texts aloud for customers of ioGrid. Programs of other people are not part of it.\n\n\
                 They take about {gb} GB of this Mac's disk. They are fetched only if 40 GB stay free after that. \
                 Once they are here, they stay also when the disk gets fuller.\n\n\
                 A customer's sound or text is worked on here and not kept. macOS locks the models in: they cannot \
                 open your files.\n\n\
                 They also work while you use this Mac. They stop by themselves while it runs on its battery, \
                 while it needs its memory for itself, and while a build or a phone runs on it.\n\n\
                 You can switch it off at any time: click the ioGrid icon at the top of the screen, then “What \
                 this Mac does…”. Then the models are deleted."
            );
            assert_eq!(
                window,
                json!({"title": "May this Mac do AI work for ioGrid?", "words": words})
            );
        }
        is_a(&service, a_mac(8, 200));
        let words = "This Mac now fetches ioGrid's AI models by itself, about 2 GB, and then measures how fast it \
            is with them. Leave it awake and on its charger until then: on its battery it waits.\n\n\
            Two things come before the first customer: your account (al…@example.com) agrees to the new terms \
            for owners, and ioGrid checks this Mac. The button opens the page of this Mac on iogrid.org. What is \
            still missing stands there as one of these buttons: “I agree”, “Ask us to look”, or at the end of the \
            page “Agree to the new terms”. If none of them is there, that page needs nothing from you now.";
        let want = json!({"title": "Thank you. AI work is switched on.", "words": words, "page": "https://iogrid.org/macs/p1"});
        assert_eq!(presses(&service, true).await["window"], want);
    }

    /// The window after a yes names three buttons of the website.
    #[test]
    fn the_page_of_a_mac_has_the_buttons_that_the_window_names() {
        let words = it_is_on(&DaemonConfig::default(), &a_mac(8, 200)).words;
        let terms = include_str!("../../../../../web/src/components/macs/terms.tsx");
        let look = include_str!("../../../../../web/src/components/macs/look.tsx");
        for (page, button) in [
            (terms, "I agree"),
            (terms, "Agree to the new terms"),
            (look, "Ask us to look"),
        ] {
            assert!(words.contains(&format!("“{button}”")), "{button}: {words}");
            assert!(page.contains(button), "the website has no “{button}”");
        }
    }

    /// The app has the name of its item itself, and opens our website only.
    #[test]
    fn the_menu_bar_app_fits_to_it() {
        macro_rules! app {
            ($file:literal) => {
                include_str!(concat!(
                    "../../../../../installer/macos/statusbar/Sources/IogriddStatusbar/",
                    $file
                ))
            };
        }
        assert!(app!("main.swift").contains(&format!("used ? \"{ITEM}\"")));
        let question = app!("Question.swift");
        assert!(question.contains("hasPrefix(\"https://iogrid.org/macs/\")"));
        assert!(question.contains("ask(\"question\", yes: yes)"));
    }
}
