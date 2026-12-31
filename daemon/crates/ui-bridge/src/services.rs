//! The page "What this Mac does", for its owner in a browser on this Mac.
//!
//! `iogridd services` opens it with a secret behind the `#`, which no server and no log of one sees. As with
//! [`crate::door`], everybody on this machine reaches the port, and through a browser every website does. So the
//! same care: only the address itself, a click only from the page here, no frame around it, and without the secret
//! nobody hears more than from a page that does not exist. What does not fit is not quoted, not even in a log.

use std::sync::Arc;

use async_trait::async_trait;
use axum::body::Bytes;
use axum::extract::{DefaultBodyLimit, State};
use axum::http::{header, HeaderMap, StatusCode};
use axum::response::Response;
use axum::routing::get;
use axum::Router;
use serde::Deserialize;

use crate::door::{answer, is, is_from, nothing};

/// What the page sends. It has no `Debug`: there is a secret in it.
#[derive(Clone, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct Click {
    /// The secret of the page.
    pub secret: String,
    /// What the owner wants.
    pub what: What,
}

/// One of the things that the owner can do on the page. It has no `Debug`: there is the key of an iPhone in it.
#[derive(Clone, PartialEq, Eq, Deserialize)]
#[serde(tag = "do", rename_all = "kebab-case", deny_unknown_fields)]
pub enum What {
    /// Nothing: the page looks how it is.
    Look,
    /// That this Mac stays awake on its charger.
    Awake {
        /// Or sleeps as it likes.
        on: bool,
    },
    /// That visitors of a demo connect straight to this Mac, and see the address of this home.
    DemoDirect {
        /// Or through ioGrid only.
        on: bool,
    },
    /// ioGrid's AI models on this Mac.
    Models {
        /// Or off.
        on: bool,
    },
    /// Programs of ioGrid's customers beside them, each in a virtual machine.
    Programs {
        /// Or off.
        on: bool,
    },
    /// Help with signing in.
    Help {
        /// Or off.
        on: bool,
    },
    /// That other people may sign in through this Mac too.
    HelpOthers {
        /// Or off.
        on: bool,
    },
    /// A code that lets one iPhone in.
    LetIn,
    /// This iPhone is let in no more.
    TakeOut {
        /// Its public key.
        key: String,
    },
}

/// Does what the page wants. The program behind this crate has one.
#[async_trait]
pub trait Services: Send + Sync {
    /// Do it, and say how it is then, as JSON. `None`: no such page is open.
    async fn click(&self, click: Click) -> Option<String>;
}

/// A click is a line.
const MOST: usize = 1024;

#[derive(Clone)]
struct Here {
    services: Arc<dyn Services>,
    /// `127.0.0.1:7777`.
    address: Arc<str>,
}

/// `address` is the one on which this program listens.
pub(crate) fn router(services: Arc<dyn Services>, address: &str) -> Router {
    Router::new()
        .route("/services", get(page).post(click))
        .route("/services.js", get(script))
        .route("/services.css", get(style))
        .layer(DefaultBodyLimit::max(MOST))
        .with_state(Here {
            services,
            address: address.into(),
        })
}

const PAGE: &str = include_str!("services/services.html");
const SCRIPT: &str = include_str!("services/services.js");
const STYLE: &str = include_str!("services/services.css");
const JSON: &str = "application/json";

fn file(here: &Here, headers: &HeaderMap, kind: &'static str, text: &'static str) -> Response {
    if !is(headers, header::HOST, &here.address) {
        return nothing();
    }
    answer(StatusCode::OK, kind, text)
}

async fn page(State(here): State<Here>, headers: HeaderMap) -> Response {
    file(&here, &headers, "text/html; charset=utf-8", PAGE)
}

async fn script(State(here): State<Here>, headers: HeaderMap) -> Response {
    file(&here, &headers, "text/javascript; charset=utf-8", SCRIPT)
}

async fn style(State(here): State<Here>, headers: HeaderMap) -> Response {
    file(&here, &headers, "text/css; charset=utf-8", STYLE)
}

async fn click(State(here): State<Here>, headers: HeaderMap, body: Bytes) -> Response {
    if !is_from(&headers, &here.address) || !is(&headers, header::CONTENT_TYPE, JSON) {
        return nothing();
    }
    let Ok(click) = serde_json::from_slice(&body) else {
        return nothing();
    };
    match here.services.click(click).await {
        Some(now) => answer(StatusCode::OK, JSON, now),
        None => nothing(),
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use axum::body::Body;
    use axum::http::Request;
    use parking_lot::Mutex;
    use tower::ServiceExt;

    const ADDRESS: &str = "127.0.0.1:7777";
    const OWN: &str = "http://127.0.0.1:7777";
    const CLICK: &str = r#"{"secret":"s","what":{"do":"help","on":true}}"#;

    #[derive(Default)]
    struct Heard(Mutex<Vec<Click>>);

    #[async_trait]
    impl Services for Heard {
        async fn click(&self, click: Click) -> Option<String> {
            let ok = click.secret == "s";
            self.0.lock().push(click);
            ok.then(|| "words".into())
        }
    }

    async fn ask(
        services: &Arc<Heard>,
        method: &str,
        path: &str,
        headers: &[(&str, &str)],
        body: &str,
    ) -> (StatusCode, HeaderMap, String) {
        let mut request = Request::builder().method(method).uri(path);
        for (name, value) in headers {
            request = request.header(*name, *value);
        }
        let request = request.body(Body::from(body.to_string())).unwrap();
        let services: Arc<dyn Services> = services.clone();
        let answer = router(services, ADDRESS).oneshot(request).await.unwrap();
        let (head, body) = answer.into_parts();
        let body = axum::body::to_bytes(body, 1 << 20).await.unwrap();
        let text = String::from_utf8(body.to_vec()).unwrap();
        (head.status, head.headers, text)
    }

    const HOST: (&str, &str) = ("host", ADDRESS);
    const ORIGIN: (&str, &str) = ("origin", OWN);
    const KIND: (&str, &str) = ("content-type", JSON);

    #[tokio::test]
    async fn the_page_brings_the_clicks() {
        let services = Arc::new(Heard::default());
        for (path, kind) in [
            ("/services", "text/html"),
            ("/services.js", "text/javascript"),
            ("/services.css", "text/css"),
        ] {
            let (status, headers, text) = ask(&services, "GET", path, &[HOST], "").await;
            assert_eq!(status, StatusCode::OK, "{path}");
            let header = |name: &str| headers[name].to_str().unwrap().to_string();
            assert!(header("content-type").starts_with(kind), "{path}");
            assert!(header("content-security-policy").contains("frame-ancestors 'none'"));
            assert_eq!(header("cache-control"), "no-store");
            assert!(!text.is_empty());
        }
        let own = [HOST, ORIGIN, KIND];
        for what in [
            r#"{"do":"look"}"#,
            r#"{"do":"awake","on":false}"#,
            r#"{"do":"demo-direct","on":false}"#,
            r#"{"do":"models","on":false}"#,
            r#"{"do":"programs","on":true}"#,
            r#"{"do":"help","on":true}"#,
            r#"{"do":"help-others","on":true}"#,
            r#"{"do":"let-in"}"#,
            r#"{"do":"take-out","key":"k"}"#,
        ] {
            let body = format!(r#"{{"secret":"s","what":{what}}}"#);
            let (status, _, text) = ask(&services, "POST", "/services", &own, &body).await;
            assert_eq!((status, text.as_str()), (StatusCode::OK, "words"), "{what}");
        }
        let heard: Vec<What> = services.0.lock().iter().map(|c| c.what.clone()).collect();
        let want = [
            What::Look,
            What::Awake { on: false },
            What::DemoDirect { on: false },
            What::Models { on: false },
            What::Programs { on: true },
            What::Help { on: true },
            What::HelpOthers { on: true },
            What::LetIn,
            What::TakeOut { key: "k".into() },
        ];
        assert!(heard == want);
    }

    /// Two switches with one name would both do what is said at the first.
    #[test]
    fn no_name_on_the_page_is_there_twice() {
        let mut names: Vec<&str> = PAGE.split(" id=\"").skip(1).collect();
        assert!(names.len() > 10);
        for name in &mut names {
            *name = name.split('"').next().unwrap();
        }
        names.sort_unstable();
        let twice: Vec<_> = names.windows(2).filter(|two| two[0] == two[1]).collect();
        assert!(twice.is_empty(), "{twice:?}");
    }

    /// The owner reads this before he switches it on.
    #[test]
    fn the_page_counts_its_switches() {
        assert_eq!(PAGE.matches(r#"role="switch""#).count(), 6);
        let text = "The first switch is on by itself on a Mac that builds apps, and the second on every Mac. Each of the other four is off until you switch it on.";
        assert!(SCRIPT.contains(text));
        let words: Vec<&str> = PAGE.split_whitespace().collect();
        assert!(words.join(" ").contains(
            "On its battery it sleeps as you are used to. While it builds an app for somebody, gets ready what it \
             builds with or takes a new version of ioGrid, it stays awake until that is done, whatever you choose here."
        ));
    }

    /// What a visitor learns, what the switch does not hide, and from when on it counts.
    #[test]
    fn the_page_says_who_sees_the_address_of_his_home() {
        let words: Vec<&str> = PAGE.split_whitespace().collect();
        assert!(words.join(" ").contains(
            "These visitors of a demo may connect straight to this Mac, because the app answers them sooner that way. They \
             can then see the address of your home on the internet (its IP address), and look up from it your region and \
             your internet provider. </p> <p> With this off, everything between them and the phone goes through ioGrid. \
             The app itself still uses your internet connection: its maker can see that address all the same, and a visitor \
             too if the app shows it. What you choose counts from the next phone on; one that runs now goes on as it is. </p> \
             <label><input id=\"direct-on\""
        ));
        assert!(SCRIPT.contains(r#"by("direct-on").checked = now.demo_direct;"#));
        assert!(SCRIPT.contains(r#"wants({ do: "demo-direct", on: e.target.checked })"#));
    }

    #[test]
    fn the_page_says_what_it_costs_him() {
        let text = "An iPhone that you let in here can sign in to Apple through \
            this Mac. It learns this Mac's serial number and forgets it after a minute at most. Apple sees this Mac each time and may \
            block it: then iCloud, iMessage and the App Store can stop working on it, also for you. Apple's terms \
            do not provide for this. You can switch it off at any time; the serial number cannot be taken back.";
        let words: Vec<&str> = PAGE.split_whitespace().collect();
        assert!(words.join(" ").contains(text));
        let text = "Customers of ioGrid run programs of their own on this Mac. Each has a small virtual machine of \
            its own: it sees nothing of yours, and it has neither the internet nor your home network. While one \
            runs, it takes processors, memory and disk of this Mac, and builds and AI models wait when they do \
            not fit beside it. When this Mac also builds or shows phones, it takes only programs that end within an \
            hour. <span id=\"programs-free\"> 40 GB of the disk stay free.</span> You can switch it off at any time; \
            then the program ends within a minute, and all that belongs to it is deleted.";
        assert!(words.join(" ").contains(text));
        // The number is that of this Mac, and nothing looks at the disk again once the models are here.
        let text = "They are fetched only if <span id=\"models-free\">40</span> GB stay free after that, and once they are \
            here they stay also when the disk gets fuller.";
        assert!(words.join(" ").contains(text));
        assert!(SCRIPT.contains("by(\"models-free\"), String(now.free_gb)"));
        // And this before the second switch, in this order: what cannot be taken back comes first.
        let text = "People you do not know sign in to Apple through this Mac. They learn this Mac's serial number, and that \
            cannot be taken back. Apple may block this Mac, also for you: then iCloud, iMessage and the App Store can stop \
            working on it. Apple's terms do not provide for this. </p> <p> Whoever has ioGrid's server in his hands could \
            read what this Mac tells these people for Apple: nine values, its serial number among them. Of an iPhone \
            that you let in with the code he cannot read them. </p> <p> ioGrid sends them here, at most three new iPhones \
            a day, and five at the same time together with yours. You learn nothing about these people. One that has not \
            asked for 30 days loses its place. You see each iPhone below and can remove it. You can switch this off at any \
            time; then all of them are out at once. </p> <label><input id=\"others-on\"";
        assert!(words.join(" ").contains(text));
    }

    #[tokio::test]
    async fn a_website_and_whoever_has_no_secret_get_nothing() {
        let services = Arc::new(Heard::default());
        let others: [&[(&str, &str)]; 10] = [
            // Another website, one without a name, and one that has no page at all.
            &[HOST, ("origin", "https://iogrid.org"), KIND],
            &[HOST, ("origin", "null"), KIND],
            &[HOST, KIND],
            // Another program of this Mac with a page of its own.
            &[HOST, ("origin", "http://127.0.0.1:8080"), KIND],
            // A name that leads to this machine.
            &[("host", "evil.example:7777"), ORIGIN, KIND],
            &[
                ("host", "evil.example:7777"),
                ("origin", "http://evil.example:7777"),
                KIND,
            ],
            &[("host", "localhost:7777"), ORIGIN, KIND],
            // Two are none.
            &[HOST, ORIGIN, ("origin", "https://iogrid.org"), KIND],
            // A form can send these without asking first.
            &[HOST, ORIGIN, ("content-type", "text/plain")],
            &[HOST, ORIGIN],
        ];
        let is_nothing = |(status, headers, text): (StatusCode, HeaderMap, String)| {
            assert!(headers.get("access-control-allow-origin").is_none());
            (status, text) == (StatusCode::NOT_FOUND, String::new())
        };
        for headers in others {
            let got = ask(&services, "POST", "/services", headers, CLICK).await;
            assert!(is_nothing(got), "{headers:?}");
        }
        for path in ["/services", "/services.js", "/services.css"] {
            let headers = [("host", "evil.example:7777")];
            assert!(is_nothing(ask(&services, "GET", path, &headers, "").await));
        }
        // What does not fit is not quoted.
        for body in [
            "",
            "{\"secret",
            r#"{"secret":["secret"],"what":{"do":"look"}}"#,
            r#"{"secret":"s","what":{"do":"secret"}}"#,
            r#"{"secret":"s","what":{"do":"look"},"secret2":1}"#,
        ] {
            let own = [HOST, ORIGIN, KIND];
            let got = ask(&services, "POST", "/services", &own, body).await;
            assert!(is_nothing(got), "{body}");
        }
        // What a browser asks before a script of another website may send something.
        let before = [HOST, ("origin", "https://iogrid.org")];
        let (status, headers, _) = ask(&services, "OPTIONS", "/services", &before, "").await;
        assert!(status.is_client_error());
        assert!(headers.get("access-control-allow-origin").is_none());
        let long = format!("{CLICK}{}", " ".repeat(MOST));
        let (status, _, _) =
            ask(&services, "POST", "/services", &[HOST, ORIGIN, KIND], &long).await;
        assert_eq!(status, StatusCode::PAYLOAD_TOO_LARGE);
        assert!(services.0.lock().is_empty());

        let wrong = CLICK.replace("\"s\"", "\"x\"");
        let own = [HOST, ORIGIN, KIND];
        assert!(is_nothing(
            ask(&services, "POST", "/services", &own, &wrong).await
        ));
    }
}
