//! The two people of `docs/contracts/sign-in-help-v1.md` in one program: the owner of a Mac, who switches the help on
//! there and lets an iPhone in, and that iPhone, which asks once, over our service. `installer/test/help-over-the-line.sh`
//! starts it in the session of the owner.
//!
//! **The values are in the memory of this program alone.** It says their names and whether each has the right form.
//! What it says of somebody else's words goes through [`Seen::hides`].

#[cfg(unix)]
mod iphone;

#[cfg(not(unix))]
fn main() {}

#[cfg(unix)]
#[tokio::main]
async fn main() {
    std::process::exit(i32::from(!on_a_mac::all().await));
}

#[cfg(unix)]
mod on_a_mac {
    use std::path::{Path, PathBuf};
    use std::process::Stdio;
    use std::time::{Duration, Instant, SystemTime, UNIX_EPOCH};

    use base64::prelude::{Engine, BASE64_STANDARD};
    use serde_json::{json, Value};
    use tokio::io::{AsyncBufReadExt, AsyncWriteExt, BufReader, Lines};
    use tokio::net::unix::{OwnedReadHalf, OwnedWriteHalf};
    use tokio::net::UnixStream;
    use tokio::time::{sleep, timeout};

    use crate::iphone::{forms, IPhone};

    /// Whether a text has the form of this value.
    type Form = fn(&str) -> bool;
    const NINE: [(&str, Form); 9] = [
        ("one_time_password", is_base64),
        ("machine_id", is_base64),
        ("serial_number", |v| {
            (8..=14).contains(&v.len()) && v.bytes().all(|b| b.is_ascii_alphanumeric())
        }),
        ("machine_number", |v| {
            let parts: Vec<usize> = v.split('-').map(str::len).collect();
            parts == [8, 4, 4, 4, 12] && v.bytes().all(|b| b == b'-' || b.is_ascii_hexdigit())
        }),
        ("model", |v| {
            let numbers = v.trim_start_matches(|c: char| c.is_ascii_alphabetic());
            numbers.len() < v.len() && numbers.split(',').count() == 2 && are_numbers(numbers, ',')
        }),
        ("macos", |v| are_numbers(v, '.')),
        ("build", |v| {
            let rest = v.trim_start_matches(|c: char| c.is_ascii_digit());
            let digits = rest.trim_start_matches(|c: char| c.is_ascii_uppercase());
            let number = digits.trim_end_matches(|c: char| c.is_ascii_lowercase());
            rest.len() < v.len() && digits.len() + 1 == rest.len() && are_numbers(number, '.')
        }),
        ("cfnetwork", |v| are_numbers(v, '.')),
        ("darwin", |v| are_numbers(v, '.')),
    ];

    fn is_base64(text: &str) -> bool {
        BASE64_STANDARD.decode(text).is_ok_and(|b| b.len() >= 8)
    }

    fn are_numbers(text: &str, between: char) -> bool {
        text.split(between)
            .all(|n| !n.is_empty() && n.bytes().all(|b| b.is_ascii_digit()))
    }

    struct Kit {
        /// The control socket of the program.
        socket: PathBuf,
        program: PathBuf,
        /// Where our service answers.
        service: String,
        /// The file of the part in the session of the owner.
        agent: PathBuf,
        /// All that this kit has written down, and the program.
        logs: PathBuf,
        /// This program asks here for the log of the Mac's program, which only root reads.
        wish: PathBuf,
        http: reqwest::Client,
    }

    /// What must be in no log.
    #[derive(Default)]
    struct Seen {
        values: Vec<(String, String)>,
        keys: Vec<String>,
    }

    pub async fn all() -> bool {
        let given: Vec<String> = std::env::args().skip(1).collect();
        let [socket, program, service, agent, logs, wish] = &given[..] else {
            println!("BAD  sign_in_help <control socket> <iogridd> <our service> <file of the agent> <logs> <wish>");
            return false;
        };
        let http = reqwest::Client::builder().no_proxy();
        let kit = Kit {
            socket: socket.into(),
            program: program.into(),
            service: service.into(),
            agent: agent.into(),
            logs: logs.into(),
            wish: wish.into(),
            http: http.timeout(Duration::from_secs(30)).build().unwrap(),
        };
        let mut seen = Seen::default();
        let went = kit.goes(&mut seen).await;
        if let Err(why) = &went {
            println!("BAD  {}", seen.hides(why));
            match kit.switches_off().await {
                Ok(()) => println!("After that the help is switched off."),
                Err(why) => println!("BAD  the help may still be on: {}", seen.hides(&why)),
            }
        }
        let logs = kit.logs().await;
        let clean = match &logs {
            Ok(logs) => seen.is_in_none(logs),
            Err(why) => {
                println!("BAD  nobody has looked for the values: {}", seen.hides(why));
                false
            }
        };
        if let (Err(_), Ok(logs)) = (&went, &logs) {
            for (file, text) in logs {
                println!("--- the end of {file}");
                let lines: Vec<&str> = text.lines().collect();
                for line in &lines[lines.len().saturating_sub(12)..] {
                    println!("  | {}", seen.hides(line));
                }
            }
        }
        went.is_ok() && clean
    }

    impl Kit {
        async fn goes(&self, seen: &mut Seen) -> Result<(), String> {
            let page = Page::open(self).await?;
            let now = page.click(json!({"do": "look"})).await?;
            for what in ["models", "help"] {
                if now[what]["on"] != false {
                    return Err(format!("before the first click this is on: {what}"));
                }
            }
            if !now["help_cannot"].is_null() {
                let why = now["help_cannot"].as_str().unwrap_or_default();
                return Err(format!("this Mac cannot help: {why}"));
            }
            println!("GOOD the page of this Mac: AI models off, help with signing in off");

            let now = page.click(json!({"do": "help", "on": true})).await?;
            if now["help"]["on"] != true {
                return Err("the help does not go on".into());
            }
            println!("GOOD the owner switched the help on, by POST /services, which is what the switch on the page calls");

            let _services = self.puts_the_agent(page).await?;
            println!("GOOD 'iogridd services' put its part into the session, and that part is at the program");

            let page = Page::open(self).await?;
            let now = page.click(json!({"do": "let-in"})).await?;
            let code = read(&now["code"])?;
            let (mut phone, mut other) = (IPhone::new(), IPhone::new());
            let not_one = "the code on the page is none for an iPhone";
            let joins = phone.reads(&code).ok_or(not_one)?;
            let comes_late = other.reads(&code).ok_or(not_one)?;
            seen.keys.push(code);
            seen.keys.push(phone.place.clone());
            let keys = phone.secrets.iter().chain(&other.secrets);
            seen.keys.extend(keys.flat_map(|key| forms(key)));

            // The line may still be on its way.
            let (status, answer) = self
                .post_while("mac_gone", &phone.place, "join", joins)
                .await?;
            if status != 200 {
                return Err(refused("the iPhone is not let in", status, &answer));
            }
            if !phone.is_let_in(&answer) {
                return Err("the Mac has not signed that this iPhone is let in".into());
            }
            println!("GOOD an iPhone read the code off the page and was let in over the line: 200, signed by the key in the code");

            let question = phone.asks(|_| {});
            seen.keys
                .extend(phone.secrets.iter().flat_map(|key| forms(key)));
            let (status, answer) = self.post(&phone.place, "ask", question).await?;
            if status != 200 {
                return Err(refused("the question was not answered", status, &answer));
            }
            let opened = phone.opens(&answer).ok_or(
                "the answer is not signed by the Mac of the code, or it is not for this iPhone",
            )?;
            let names = seen.takes(&opened)?;
            let raw = String::from_utf8_lossy(&answer).into_owned();
            if let Some((name, _)) = seen.values.iter().find(|(_, v)| stands_in(&raw, v)) {
                return Err(format!("our service could read this in the answer: {name}"));
            }
            println!("GOOD it asked once, and only it can read the answer: nine values, each of the right form: {names}");

            let (status, answer) = self.post(&other.place, "join", comes_late).await?;
            let no = refused("another iPhone with the same code", status, &answer);
            if (status, error(&answer).0.as_str()) != (403, "not_let_in") {
                return Err(no);
            }
            println!("GOOD {no}");

            // Never with our real service: there somebody's iPhone could find a Mac that is thrown away.
            if let Ok(ticket) = std::env::var("FIND_TICKET") {
                self.other_people(page, seen, &ticket).await?;
            } else {
                drop(page);
            }
            self.switches_off().await?;
            self.agent_is(false).await?;
            let question = phone.asks(|_| {});
            // As long as the line is not over, the Mac says this itself.
            let (status, answer) = self
                .post_while("off", &phone.place, "ask", question)
                .await?;
            let no = refused("the iPhone that was let in", status, &answer);
            if (status, error(&answer).0.as_str()) != (503, "mac_gone") {
                return Err(format!("switched off; {no}"));
            }
            println!(
                "GOOD switched off: the line is gone, nothing of ours is in the session, and {no}"
            );
            Ok(())
        }

        /// iPhones of somebody else come by themselves (docs/contracts/sign-in-help-find-v1.md).
        async fn other_people(
            &self,
            page: Page,
            seen: &mut Seen,
            ticket: &str,
        ) -> Result<(), String> {
            let mut phone = IPhone::new();
            seen.keys.push(ticket.into());
            let mut hides = |phone: &IPhone| {
                let keys = phone.secrets.iter().flat_map(|key| forms(key));
                seen.keys.extend(keys);
            };
            let looks = phone.looks(Some(ticket));
            hides(&phone);
            let (status, answer) = self.find(looks).await?;
            let no = refused("before the second switch", status, &answer);
            if (status, error(&answer).0.as_str()) != (503, "none_free") {
                return Err(no);
            }
            println!("GOOD {no}");

            let now = page.click(json!({"do": "help-others", "on": true})).await?;
            if now["help"]["others"] != true {
                return Err("the second switch does not go on".into());
            }
            let mut stranger = IPhone::new();
            let looks = stranger.looks(None);
            hides(&stranger);
            // The line that says so may still be on its way, so this proves something only with the next step.
            sleep(Duration::from_secs(5)).await;
            let (status, answer) = self.find(looks).await?;
            let no = refused("without a ticket", status, &answer);
            if (status, error(&answer).0.as_str()) != (503, "none_free") {
                return Err(no);
            }
            println!("GOOD {no}");

            let looks = phone.looks(None);
            hides(&phone);
            let (status, answer) = self.find(looks).await?;
            if status != 200 {
                return Err(refused("with a ticket", status, &answer));
            }
            if !phone.finds(&answer) {
                return Err("the Mac has not signed that this iPhone is let in".into());
            }
            let question = phone.asks(|_| {});
            hides(&phone);
            let (status, answer) = self.post(&phone.place, "ask", question).await?;
            if status != 200 {
                return Err(refused("the question was not answered", status, &answer));
            }
            let opened = phone.opens(&answer);
            let names = seen.takes(&opened.ok_or("the answer is not for this iPhone")?)?;
            println!("GOOD the iPhone that has shown its ticket found this Mac by itself, asked once, and read: {names}");

            let now = page.click(json!({"do": "look"})).await?;
            let phones = now["help"]["phones"].as_array().cloned();
            let phones = phones.unwrap_or_default();
            let guests = phones.iter().filter(|p| p["by_itself"] == true).count();
            if (phones.len(), guests) != (2, 1) {
                return Err(format!(
                    "the page shows {} iPhones, {guests} of somebody else",
                    phones.len()
                ));
            }
            self.cannot_say_it(&mut phone, ticket, seen).await?;
            page.click(json!({"do": "help-others", "on": false}))
                .await?;
            let question = phone.asks(|_| {});
            let keys = phone.secrets.iter().flat_map(|key| forms(key));
            seen.keys.extend(keys);
            let (status, answer) = self.post(&phone.place, "ask", question).await?;
            let no = refused("the second switch is off again", status, &answer);
            if (status, error(&answer).0.as_str()) != (403, "not_let_in") {
                return Err(no);
            }
            println!("GOOD {no}");
            Ok(())
        }

        /// The Mac cannot say its values for a while: nobody new comes, and then it finds out by itself that it can again.
        async fn cannot_say_it(
            &self,
            phone: &mut IPhone,
            ticket: &str,
            seen: &mut Seen,
        ) -> Result<(), String> {
            let mut hides = |phone: &IPhone| {
                let keys = phone.secrets.iter().flat_map(|key| forms(key));
                seen.keys.extend(keys);
            };
            let mac = std::env::var_os("MADE_UP_MAC").ok_or("only with a stand-in for the Mac")?;
            let cannot = PathBuf::from(mac).join("cannot");
            std::fs::write(&cannot, "").map_err(said)?;
            let question = phone.asks(|_| {});
            hides(phone);
            // This answer comes over the line that the Mac gives up because of it.
            let (status, answer) = self.post(&phone.place, "ask", question).await?;
            let no = refused("the Mac cannot say it", status, &answer);
            if (status, error(&answer).0.as_str()) != (502, "mac_failed") {
                return Err(no);
            }
            println!("GOOD {no}");

            let mut next = IPhone::new();
            let looks = next.looks(Some(ticket));
            hides(&next);
            sleep(Duration::from_secs(5)).await;
            let (status, answer) = self.find(looks).await?;
            let no = refused("the next iPhone meanwhile", status, &answer);
            if (status, error(&answer).0.as_str()) != (503, "none_free") {
                return Err(no);
            }
            println!("GOOD {no}");

            std::fs::remove_file(&cannot).map_err(said)?;
            // It tries again after half a minute, and then its line has to come.
            sleep(Duration::from_secs(35)).await;
            let looks = next.looks(None);
            hides(&next);
            let (status, answer) = self.find(looks).await?;
            if status != 200 || !next.finds(&answer) {
                return Err(refused("the Mac can say it again", status, &answer));
            }
            hides(&next);
            println!("GOOD the Mac found out by itself that it can say it again, and the next iPhone was let in");
            Ok(())
        }

        async fn find(&self, body: String) -> Result<(u16, Vec<u8>), String> {
            self.send("find", body).await
        }

        async fn switches_off(&self) -> Result<(), String> {
            let page = Page::open(self).await?;
            let now = page.click(json!({"do": "help", "on": false})).await?;
            if now["help"]["on"] != false {
                return Err("the help does not go off".into());
            }
            Ok(())
        }

        /// `iogridd services`, as the icon at the top of the screen starts it. It opens the browser, and puts the
        /// part that asks macOS into the session. `page` counts no more with that.
        async fn puts_the_agent(&self, page: Page) -> Result<tokio::process::Child, String> {
            let words = std::fs::File::create(self.logs.join("services.log")).map_err(said)?;
            let services = tokio::process::Command::new(&self.program)
                .args(["services", "--sign-in"])
                .stdin(Stdio::null())
                .stdout(words.try_clone().map_err(said)?)
                .stderr(words)
                .kill_on_drop(true)
                .spawn()
                .map_err(said)?;
            self.agent_is(true).await?;
            drop(page);
            let until = Instant::now() + Duration::from_secs(60);
            while Page::open(self).await?.misses_the_agent().await {
                if Instant::now() > until {
                    return Err("the part in the session does not come to the program".into());
                }
                sleep(Duration::from_secs(1)).await;
            }
            Ok(services)
        }

        async fn agent_is(&self, there: bool) -> Result<(), String> {
            let until = Instant::now() + Duration::from_secs(60);
            while self.agent.exists() != there {
                if Instant::now() > until {
                    let how = if there { "did not come" } else { "stays" };
                    return Err(format!("the part in the session {how}"));
                }
                sleep(Duration::from_millis(200)).await;
            }
            Ok(())
        }

        /// Asks again as long as the answer has this code, within about a minute and each time a little later.
        async fn post_while(
            &self,
            code: &str,
            place: &str,
            wish: &str,
            body: String,
        ) -> Result<(u16, Vec<u8>), String> {
            let mut answer = self.post(place, wish, body.clone()).await?;
            for pause in [2, 4, 6, 8, 10, 12] {
                if error(&answer.1).0 != code {
                    break;
                }
                sleep(Duration::from_secs(pause)).await;
                answer = self.post(place, wish, body.clone()).await?;
            }
            Ok(answer)
        }

        async fn post(
            &self,
            place: &str,
            wish: &str,
            body: String,
        ) -> Result<(u16, Vec<u8>), String> {
            self.send(&format!("{place}/{wish}"), body).await
        }

        async fn send(&self, to: &str, body: String) -> Result<(u16, Vec<u8>), String> {
            // The door is there for everybody, so nothing here asks it more often than this.
            sleep(Duration::from_secs(2)).await;
            // An error of the library would name the address, and the place with it.
            let nobody = |e: reqwest::Error| format!("our service: {}", e.without_url());
            let at = format!("{}/v1/sign-in-help/{to}", self.service);
            let ask = self
                .http
                .post(at)
                .header("content-type", "application/json");
            let answer = ask.body(body).send().await.map_err(nobody)?;
            let status = answer.status().as_u16();
            Ok((status, answer.bytes().await.map_err(nobody)?.into()))
        }

        /// Every file of the logs. The script brings that of the program, and has written down what this has said.
        async fn logs(&self) -> Result<Vec<(String, String)>, String> {
            std::fs::write(self.wish.join("bring"), "").map_err(said)?;
            let until = Instant::now() + Duration::from_secs(60);
            while !self.wish.join("brought").exists() {
                if Instant::now() > until {
                    return Err("the log of the program did not come".into());
                }
                sleep(Duration::from_millis(200)).await;
            }
            // What is still on its way into a file.
            sleep(Duration::from_secs(1)).await;
            let mut logs = Vec::new();
            files(&self.logs, &mut logs).map_err(said)?;
            logs.sort();
            let of = |file: &Path| file.strip_prefix(&self.logs).unwrap().display().to_string();
            let read = logs.iter().map(|file| {
                let text = std::fs::read(file).map_err(said)?;
                Ok((of(file), String::from_utf8_lossy(&text).into_owned()))
            });
            read.collect()
        }
    }

    fn files(folder: &Path, all: &mut Vec<PathBuf>) -> std::io::Result<()> {
        for file in std::fs::read_dir(folder)? {
            let file = file?.path();
            if file.is_dir() {
                files(&file, all)?;
            } else {
                all.push(file);
            }
        }
        Ok(())
    }

    fn said(e: impl std::fmt::Display) -> String {
        e.to_string()
    }

    /// The code and the sentence of an answer that is none (contract, section 5).
    fn error(answer: &[u8]) -> (String, String) {
        let answer: Value = serde_json::from_slice(answer).unwrap_or_default();
        let word = |name| {
            let word = answer["error"][name].as_str();
            word.unwrap_or("(nothing)").to_owned()
        };
        (word("code"), word("message"))
    }

    fn refused(who: &str, status: u16, answer: &[u8]) -> String {
        let (code, message) = error(answer);
        format!("{who}: {status} {code}, \"{message}\"")
    }

    /// The code that the page draws. It is read as a camera would, out of what is black.
    fn read(code: &Value) -> Result<String, String> {
        let size = code["size"].as_u64().ok_or("the page shows no code")?;
        let size = usize::try_from(size).map_err(said)?;
        let path = code["path"].as_str().ok_or("the page draws no code")?;
        let mut black = vec![false; size * size];
        for piece in path.split_terminator('z') {
            let not = || "the page draws the code in another way".to_owned();
            let (x, rest) = piece
                .strip_prefix('M')
                .and_then(|p| p.split_once(' '))
                .ok_or_else(not)?;
            let (y, rest) = rest.split_once('h').ok_or_else(not)?;
            let (many, _) = rest.split_once('v').ok_or_else(not)?;
            let number = |text: &str| text.parse::<usize>().map_err(|_| not());
            let at = number(y)? * size + number(x)?;
            let its = black.get_mut(at..at + number(many)?).ok_or_else(not)?;
            its.fill(true);
        }
        let drawn = rqrr::SimpleGrid::from_func(size, |x, y| black[y * size + x]);
        let read = rqrr::Grid::new(drawn).decode();
        Ok(read
            .map_err(|e| format!("nobody can read the code: {e}"))?
            .1)
    }

    /// The page "What this Mac does", open: `iogridd services` and the browser of the owner in one.
    struct Page {
        http: reqwest::Client,
        address: String,
        secret: String,
        lines: Lines<BufReader<OwnedReadHalf>>,
        /// The page counts while this is there.
        _open: OwnedWriteHalf,
    }

    impl Page {
        async fn open(kit: &Kit) -> Result<Self, String> {
            let secret: [u8; 32] = rand::random();
            let secret: String = secret.iter().map(|b| format!("{b:02x}")).collect();
            let connection = UnixStream::connect(&kit.socket).await;
            let connection = connection.map_err(|e| format!("the control socket: {e}"))?;
            let (from, mut open) = connection.into_split();
            let ask = json!({"cmd": "services", "secret": &secret}).to_string() + "\n";
            open.write_all(ask.as_bytes()).await.map_err(said)?;
            let mut lines = BufReader::new(from).lines();
            let line = timeout(Duration::from_secs(20), lines.next_line()).await;
            let line = line.map_err(|_| "the control socket says nothing")?;
            let line = line.map_err(said)?.unwrap_or_default();
            let line: Value = serde_json::from_str(&line).unwrap_or_default();
            let Some(address) = line["say"].as_str() else {
                let why = line["error"].as_str().unwrap_or("no reason");
                return Err(format!("the page does not open: {why}"));
            };
            Ok(Self {
                http: kit.http.clone(),
                address: address.into(),
                secret,
                lines,
                _open: open,
            })
        }

        /// What the page does with a click, and how it is then.
        async fn click(&self, what: Value) -> Result<Value, String> {
            let own = self.address.trim_end_matches("/services");
            let ask = self.http.post(&self.address).header("origin", own);
            let click = json!({"secret": &self.secret, "what": &what}).to_string();
            let ask = ask.header("content-type", "application/json").body(click);
            let answer = ask.send().await.map_err(said)?;
            let status = answer.status().as_u16();
            if status != 200 {
                return Err(format!("the click {what} on the page: {status}"));
            }
            let now: Value = serde_json::from_slice(&answer.bytes().await.map_err(said)?)
                .map_err(|_| "the page got something that is no answer")?;
            match now["wrong"].as_str() {
                Some(wrong) => Err(format!("the click {what} on the page: {wrong}")),
                None => Ok(now),
            }
        }

        /// The program asks whoever has the page open for that part, at once when it is not there.
        async fn misses_the_agent(mut self) -> bool {
            timeout(Duration::from_secs(3), self.lines.next_line())
                .await
                .is_ok()
        }
    }

    impl Seen {
        /// The nine values, and returns their names.
        fn takes(&mut self, opened: &[u8]) -> Result<String, String> {
            let all: Value = serde_json::from_slice(opened)
                .map_err(|_| "what is in the answer cannot be read, and is not shown")?;
            let mut wrong = Vec::new();
            for (name, is_right) in NINE {
                match all[name].as_str() {
                    None | Some("") => wrong.push(format!("{name} is missing")),
                    Some(value) => {
                        self.values.push((name.into(), value.into()));
                        if !is_right(value) {
                            wrong.push(format!("{name} has another form"));
                        }
                    }
                }
            }
            let now = SystemTime::now().duration_since(UNIX_EPOCH).unwrap();
            if all["time"]
                .as_u64()
                .is_none_or(|time| time.abs_diff(now.as_secs()) > 60)
            {
                wrong.push("time is not now".into());
            }
            if all["version"] != 1 {
                wrong.push("version is not 1".into());
            }
            if all.as_object().is_none_or(|all| all.len() != 11) {
                wrong.push("there are not eleven fields".into());
            }
            if !wrong.is_empty() {
                return Err(format!("the answer: {}", wrong.join(", ")));
            }
            Ok(NINE.map(|(name, _)| name).join(", "))
        }

        /// Everything that a log may have in the place of a value, with its name.
        fn all(&self) -> impl Iterator<Item = (&str, &str)> {
            let values = self
                .values
                .iter()
                .map(|(name, v)| (name.as_str(), v.as_str()));
            let keys = self
                .keys
                .iter()
                .map(|k| ("a code, place or key", k.as_str()));
            values.chain(keys)
        }

        fn is_in_none(&self, logs: &[(String, String)]) -> bool {
            let mut never: Vec<(&str, String)> = Vec::new();
            for (name, text) in self.all() {
                never.push((name, text.to_owned()));
                if let ("one_time_password" | "machine_id", Ok(raw)) =
                    (name, BASE64_STANDARD.decode(text))
                {
                    never.extend(forms(&raw).map(|form| (name, form)));
                }
            }
            let mut finds = 0;
            for (file, text) in logs {
                for (name, _) in never.iter().filter(|(_, never)| stands_in(text, never)) {
                    println!("BAD  {name} is in {file}");
                    finds += 1;
                }
            }
            // Of an empty log nobody can say that nothing is in it.
            let words = [
                "help with signing in is switched on",
                "an iPhone was answered",
            ];
            let missing = words
                .iter()
                .find(|word| !logs.iter().any(|(_, text)| text.contains(**word)));
            if let Some(word) = missing {
                println!("BAD  no log has the words '{word}', so these are not all logs");
            }
            // Two iPhones may have asked: then each value was looked for as each of them got it.
            let is_known = |its: &str| self.values.iter().any(|(name, _)| name == its);
            let values = NINE.iter().filter(|(name, _)| is_known(name)).count();
            let how = if finds == 0 && values == 9 && missing.is_none() {
                "GOOD"
            } else {
                "BAD "
            };
            println!(
                "{how} looked in the {} logs for {values} values, the code and the keys: {finds} finds",
                logs.len()
            );
            how == "GOOD"
        }

        /// The words of somebody else, without what may be a value or a key: also one that did not come here.
        fn hides(&self, line: &str) -> String {
            if self.all().any(|(_, never)| stands_in(line, never)) {
                return "(this line has something that nobody shall read)".into();
            }
            let part = |c: char| c.is_ascii_alphanumeric() || "+/=_-".contains(c);
            let mut out = String::new();
            let mut word = String::new();
            for c in line.chars().chain(['\n']) {
                if part(c) {
                    word.push(c);
                    continue;
                }
                let has = |kind: fn(&u8) -> bool| word.as_bytes().iter().any(kind);
                let mixed = has(u8::is_ascii_uppercase) && has(u8::is_ascii_lowercase);
                let long = word.len() >= 16 && (mixed || has(u8::is_ascii_digit));
                out += if long { "(hidden)" } else { &word };
                word.clear();
                out.push(c);
            }
            out.trim_end().into()
        }
    }

    /// Whether `never` is in `text`. A short number counts only as a whole one, and not as the seconds of a time.
    fn stands_in(text: &str, never: &str) -> bool {
        if never.is_empty() {
            return false;
        }
        let own = |c: char| c.is_ascii_alphanumeric() || c == '.';
        text.match_indices(never).any(|(at, _)| {
            let (before, after) = (&text[..at], &text[at + never.len()..]);
            let of_a_time = before
                .strip_suffix(':')
                .is_some_and(|b| b.ends_with(|c: char| c.is_ascii_digit()));
            never.len() >= 16 || !(before.ends_with(own) || after.starts_with(own) || of_a_time)
        })
    }

    #[test]
    fn it_finds_what_is_there_and_nothing_else() {
        for there in [
            "build 26.1",
            "26.1",
            r#"{"macos":"26.1"}"#,
            "macos=26.1, more",
        ] {
            assert!(stands_in(there, "26.1"), "{there}");
        }
        for not in ["04:21:26.1 x", "26.12", "126.1", "x26.1", "26.1.2", ""] {
            assert!(!stands_in(not, "26.1"), "{not}");
        }
        let long = "a".repeat(20);
        assert!(stands_in(&format!("x{long}y"), &long));

        let mut seen = Seen::default();
        seen.values.push(("macos".into(), "26.1".into()));
        assert!(!seen.hides("it is 26.1 here").contains("26.1"));
        let token = iogrid_pass::encode(&[7; 24]);
        assert_eq!(seen.hides(&format!("a {token} b")), "a (hidden) b");
        for plain in [
            "http://127.0.0.1:7777/services does not answer",
            "/usr/local/iogrid/iogridd",
        ] {
            assert_eq!(seen.hides(plain), plain);
        }
    }

    #[test]
    fn each_value_has_its_form() {
        let good = [
            "bWFkZS11cC1wYXNzd29yZA==",
            "bWFkZS11cC1tYWNoaW5l",
            "MADEUP000001",
            "00000000-0000-4000-8000-000000000001",
            "MadeUp1,1",
            "26.0.1",
            "99Z999a",
            "9999.1.2",
            "25.9.9",
        ];
        for ((name, is_right), good) in NINE.iter().zip(good) {
            assert!(is_right(good), "{name}");
            for wrong in ["", " ", "null", "unknown value", "-"] {
                assert!(!is_right(wrong), "{name} {wrong}");
            }
        }
    }
}
