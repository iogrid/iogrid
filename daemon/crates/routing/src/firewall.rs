//! What this machine's firewall does with the traffic of VPN customers.
//!
//! The kernel forwards their packets and gives them this machine's address.
//! [`rules`] keeps that apart from everything else on the machine:
//!
//! - **Ports of their own.** Whatever port a customer sends from, these rules
//!   give his TCP and UDP one of [`CUSTOMER_PORTS`]. Below are the port the
//!   tunnels come in on, the ports Linux gives the machine's own connections
//!   (32768 to 60999, `net.ipv4.ip_local_port_range`), and the usual ports of
//!   services. The answers to a connection that has got another port, by a NAT
//!   rule of another program, are dropped.
//! - **Only answers come in on those ports** from the side the traffic goes out
//!   on. Nothing else reaches this machine there, also not a port that a
//!   container has published.
//! - **Between tunnel and WAN only**, only TCP, UDP and ICMP, and only what the
//!   kernel can assign to a connection. Anything else of the tunnel is dropped,
//!   also what is meant for this machine.
//! - **Where the customer sent it.** Rules that send a connection somewhere else
//!   (`REDIRECT`, `DNAT`: a DNS server at home, a proxy, a port that is passed
//!   on) are for the home's own traffic. They do not apply to the tunnel, and a
//!   packet that one of them has changed all the same is dropped.
//!
//! The kernel keeps up to 4535 connections of each protocol to one target (an
//! address and a port) apart in this range, and as many again to the next one.
//! On a machine whose own range was widened into this one, it keeps the
//! machine's connections apart from the customers' as well.
//!
//! The rules stand in chains of ours, called before all others. Other programs
//! change the firewall too, so the exit looks every ten seconds whether ours are
//! all there and first ([`Firewall::stand`]). They go when the exit closes; what
//! a killed daemon left is replaced at the next start. `net.ipv4.ip_forward`
//! stays on: another program may count on it by then.

use std::process::Command;

use crate::tun_forward::CUSTOMER_PORTS;

/// Our chain, one of this name in each table.
const CHAIN: &str = "IOGRID-VPN";

/// A second one in the table `nat`: what [`CHAIN`] does there is allowed only
/// after the way of a packet is chosen.
const CHAIN_IN: &str = "IOGRID-VPN-IN";

const TABLES: [&str; 3] = ["mangle", "filter", "nat"];

/// The calls of our chains: table, chain of the kernel, and ours.
const CALLS: [(&str, &str, &str); 5] = [
    ("mangle", "PREROUTING", CHAIN),
    ("nat", "PREROUTING", CHAIN_IN),
    ("filter", "INPUT", CHAIN),
    ("filter", "FORWARD", CHAIN),
    ("nat", "POSTROUTING", CHAIN),
];

const CHAINS: [(&str, &str); 4] = [
    ("mangle", CHAIN),
    ("nat", CHAIN_IN),
    ("nat", CHAIN),
    ("filter", CHAIN),
];

/// Everything our chains hold, in its order: table, chain and rule.
fn rules(tun: &str, wan: &str, network: &str) -> Vec<(&'static str, &'static str, String)> {
    let (first, last) = (CUSTOMER_PORTS.start(), CUSTOMER_PORTS.end());
    let mut rules = Vec::new();
    for protocol in ["tcp", "udp"] {
        let rule = format!(
            "-i {wan} -p {protocol} --dport {first}:{last} -m addrtype --dst-type LOCAL \
             -m conntrack ! --ctstate ESTABLISHED,RELATED -j DROP"
        );
        rules.push(("mangle", CHAIN, rule));
    }
    rules.push(("nat", CHAIN_IN, format!("-i {tun} -j ACCEPT")));
    for protocol in ["tcp", "udp"] {
        let rule =
            format!("-s {network} -o {wan} -p {protocol} -j MASQUERADE --to-ports {first}-{last}");
        rules.push(("nat", CHAIN, rule));
    }
    let icmp = format!("-s {network} -o {wan} -p icmp -j MASQUERADE");
    rules.push(("nat", CHAIN, icmp));

    let mut filter = |rule| rules.push(("filter", CHAIN, rule));
    filter(format!("-i {tun} -m conntrack --ctstate DNAT -j DROP"));
    let known = [
        // The port that the answers come to is the one the customer was given.
        ("tcp", format!("ESTABLISHED --ctrepldstport {first}:{last}")),
        ("udp", format!("ESTABLISHED --ctrepldstport {first}:{last}")),
        ("icmp", "ESTABLISHED,RELATED".to_owned()),
    ];
    for (protocol, state) in known {
        for way in [format!("-i {tun} -o {wan}"), format!("-i {wan} -o {tun}")] {
            filter(format!(
                "{way} -p {protocol} -m conntrack --ctstate {state} -j ACCEPT"
            ));
        }
    }
    for protocol in ["tcp", "udp", "icmp"] {
        filter(format!(
            "-i {tun} -o {wan} -p {protocol} -m conntrack --ctstate NEW -j ACCEPT"
        ));
    }
    filter(format!("-i {tun} -j DROP"));
    filter(format!("-o {tun} -j DROP"));
    rules
}

/// Runs one `iptables` command and gives what it printed, or why it failed.
type Run = Box<dyn Fn(&str) -> Result<String, String> + Send + Sync>;

fn iptables(command: &str) -> Result<String, String> {
    let done = Command::new("iptables")
        .args(["-w", "10"]) // seconds, while another program changes the rules
        .args(command.split(' '))
        .output()
        .map_err(|e| format!("starting iptables: {e}"))?;
    if done.status.success() {
        return Ok(String::from_utf8_lossy(&done.stdout).into_owned());
    }
    let why = String::from_utf8_lossy(&done.stderr);
    Err(format!("iptables {command}: {}", why.trim()))
}

/// Our rules, for as long as this value lives.
pub(crate) struct Firewall {
    run: Run,
    rules: Vec<(&'static str, &'static str, String)>,
    /// How iptables lists them; `None` = they are not all set.
    set: Option<Vec<String>>,
}

impl Firewall {
    /// `network` is that of the tunnel; `wan` the interface customers' traffic
    /// goes out on.
    pub(crate) fn install(tun: &str, wan: &str, network: &str) -> Result<Self, String> {
        Self::install_with(Box::new(iptables), tun, wan, network)
    }

    fn install_with(run: Run, tun: &str, wan: &str, network: &str) -> Result<Self, String> {
        // When a command below fails, dropping this removes what is there.
        let mut ours = Self {
            run,
            rules: rules(tun, wan, network),
            set: None,
        };
        ours.remove_rules_of_earlier_versions(tun);
        ours.set()?;
        Ok(ours)
    }

    /// Whether ours are all there and before all others.
    pub(crate) fn stand(&self) -> Result<bool, String> {
        Ok(self.set.is_some() && self.set == Some(self.listed()?))
    }

    /// Set ours, in place of what is there of them.
    pub(crate) fn set(&mut self) -> Result<(), String> {
        self.set = None;
        let _ = self.remove(); // mostly there is nothing to remove
        for (table, chain) in CHAINS {
            (self.run)(&format!("-t {table} -N {chain}"))?;
        }
        for (table, chain, rule) in &self.rules {
            (self.run)(&format!("-t {table} -A {chain} {rule}"))?;
        }
        for (table, from, chain) in CALLS {
            (self.run)(&format!("-t {table} -I {from} 1 -j {chain}"))?;
        }
        let listed = self.listed()?;
        let first = |from, chain| listed.contains(&format!("-A {from} -j {chain}"));
        if listed.len() != CALLS.len() + self.rules.len()
            || !CALLS.iter().all(|(_, from, chain)| first(from, chain))
        {
            return Err("another program is changing the firewall".into());
        }
        self.set = Some(listed);
        Ok(())
    }

    /// What iptables lists of ours: the rules of our chains, and of the
    /// kernel's chains that call them the first rule, whosever that is.
    fn listed(&self) -> Result<Vec<String>, String> {
        let mut ours = Vec::new();
        for table in TABLES {
            let all = (self.run)(&format!("-t {table} -S"))?;
            let of = |chain: &str| {
                let begin = format!("-A {chain} ");
                let rules = all.lines().filter(move |rule| rule.starts_with(&begin));
                rules.map(str::to_owned)
            };
            for (_, from, _) in CALLS.iter().filter(|call| call.0 == table) {
                ours.extend(of(from).next());
            }
            for (_, chain) in CHAINS.iter().filter(|chain| chain.0 == table) {
                ours.extend(of(chain));
            }
        }
        Ok(ours)
    }

    /// Remove our chains, also those of an earlier run.
    fn remove(&self) -> Result<(), String> {
        for (table, from, chain) in CALLS {
            while (self.run)(&format!("-t {table} -D {from} -j {chain}")).is_ok() {}
        }
        let mut result = Ok(());
        for (table, chain) in CHAINS {
            let emptied = (self.run)(&format!("-t {table} -F {chain}"));
            let removed = emptied.and_then(|_| (self.run)(&format!("-t {table} -X {chain}")));
            result = result.and(removed.map(drop));
        }
        result
    }

    /// Earlier versions put three rules among the machine's own and left them
    /// there. The two in FORWARD name the tunnel, so they are ours, and they
    /// name the interface of the third. Without them nothing tells such a third
    /// rule from one of the owner's, and it stays.
    fn remove_rules_of_earlier_versions(&self, tun: &str) {
        let Ok(listed) = (self.run)("-t filter -S FORWARD") else {
            return;
        };
        let (to_wan, from_wan) = (format!("-i {tun} -o "), format!(" -o {tun} "));
        let mut old = Vec::new();
        for rule in listed.lines().filter_map(|l| l.strip_prefix("-A FORWARD ")) {
            let wan = rule.strip_prefix(&to_wan);
            let wan = wan.and_then(|rest| rest.strip_suffix(" -j ACCEPT"));
            if let Some(wan) = wan.filter(|wan| !wan.contains(' ')) {
                old.push(format!("-t filter -D FORWARD {rule}"));
                // An owner who had this very rule loses it here, once.
                old.push(format!("-t nat -D POSTROUTING -o {wan} -j MASQUERADE"));
            } else if rule.contains(&from_wan) && rule.ends_with("RELATED,ESTABLISHED -j ACCEPT") {
                old.push(format!("-t filter -D FORWARD {rule}"));
            }
        }
        for command in old {
            match (self.run)(&command) {
                Ok(_) => tracing::warn!(
                    "removed a firewall rule of an earlier daemon: iptables {command}"
                ),
                Err(error) => tracing::warn!(%error, "a rule of an earlier daemon stays"),
            }
        }
    }
}

impl Drop for Firewall {
    fn drop(&mut self) {
        match self.remove() {
            Ok(()) => tracing::info!("removed the VPN exit's rules from the firewall"),
            Err(error) => tracing::warn!(%error, "removing the VPN exit's rules failed"),
        }
    }
}

#[cfg(test)]
pub(crate) mod tests {
    use super::*;
    use std::sync::{Arc, Mutex};

    /// The firewall of a machine in memory, as far as our commands need it.
    #[derive(Clone, Default)]
    pub(crate) struct Machine(Arc<Mutex<State>>);

    #[derive(Default)]
    struct State {
        /// Table, chain, and the rules in it.
        chains: Vec<(String, String, Vec<String>)>,
        /// A command that contains this fails.
        broken: Option<&'static str>,
    }

    impl Machine {
        /// With these rules of its own, each as `table chain rule`.
        pub(crate) fn with(rules: &[&str]) -> Self {
            let machine = Self::default();
            machine.flush();
            for rule in rules {
                let (table, rule) = rule.split_once(' ').unwrap();
                machine.run(&format!("-t {table} -A {rule}")).unwrap();
            }
            machine
        }

        /// Every rule and every chain but the kernel's goes, as with
        /// `nft flush ruleset`.
        pub(crate) fn flush(&self) {
            let kernels = CALLS.map(|(table, chain, _)| (table.into(), chain.into(), Vec::new()));
            self.0.lock().unwrap().chains = kernels.to_vec();
        }

        /// From now on commands with `part` in them fail.
        pub(crate) fn break_at(&self, part: Option<&'static str>) {
            self.0.lock().unwrap().broken = part;
        }

        pub(crate) fn run(&self, command: &str) -> Result<String, String> {
            let mut state = self.0.lock().unwrap();
            if state.broken.is_some_and(|part| command.contains(part)) {
                return Err("broken".into());
            }
            let mut words = command.splitn(5, ' ');
            assert_eq!(words.next(), Some("-t"), "{command}");
            let (table, action) = (words.next().unwrap(), words.next().unwrap());
            let (chain, rest) = (
                words.next().unwrap_or("*"),
                words.next().unwrap_or_default(),
            );
            if action == "-S" {
                let listed = state.chains.iter().filter(|(t, _, _)| t == table);
                let listed = listed.filter(|(_, c, _)| chain == "*" || chain == c);
                let lines = listed.flat_map(|(_, chain, rules)| {
                    let rules = rules.iter().map(move |rule| format!("-A {chain} {rule}\n"));
                    std::iter::once(format!("-N {chain}\n")).chain(rules)
                });
                return Ok(lines.collect());
            }
            let called = format!("-j {chain}");
            let in_use = state
                .chains
                .iter()
                .any(|(t, _, rules)| t == table && rules.contains(&called));
            let at = state
                .chains
                .iter()
                .position(|(t, c, _)| t == table && c == chain);
            if action == "-N" {
                if at.is_some() {
                    return Err("Chain already exists.".into());
                }
                let new = (table.to_owned(), chain.to_owned(), Vec::new());
                state.chains.push(new);
                return Ok(String::new());
            }
            let at = at.ok_or("No chain/target/match by that name.")?;
            let rules = &mut state.chains[at].2;
            match action {
                "-A" => rules.push(rest.into()),
                "-I" => rules.insert(0, rest.strip_prefix("1 ").unwrap().into()),
                "-F" => rules.clear(),
                "-X" if in_use || !rules.is_empty() => return Err("Directory not empty.".into()),
                "-X" => drop(state.chains.remove(at)),
                "-D" => {
                    let rule = rules.iter().position(|rule| rule == rest);
                    rules.remove(rule.ok_or("Bad rule (does a matching rule exist?).")?);
                }
                _ => panic!("{command}"),
            }
            Ok(String::new())
        }

        pub(crate) fn install(&self, tun: &str, wan: &str) -> Result<Firewall, String> {
            let machine = self.clone();
            let run = Box::new(move |command: &str| machine.run(command));
            Firewall::install_with(run, tun, wan, "10.66.0.1/16")
        }

        /// Every rule, as `table chain rule`.
        pub(crate) fn rules(&self) -> Vec<String> {
            let state = self.0.lock().unwrap();
            let chains = state.chains.iter();
            chains
                .flat_map(|(table, chain, rules)| {
                    rules
                        .iter()
                        .map(move |rule| format!("{table} {chain} {rule}"))
                })
                .collect()
        }

        fn chains(&self) -> usize {
            self.0.lock().unwrap().chains.len()
        }
    }

    const OURS: [&str; 23] = [
        "mangle PREROUTING -j IOGRID-VPN",
        "nat PREROUTING -j IOGRID-VPN-IN",
        "filter INPUT -j IOGRID-VPN",
        "filter FORWARD -j IOGRID-VPN",
        "nat POSTROUTING -j IOGRID-VPN",
        "mangle IOGRID-VPN -i eth0 -p tcp --dport 61001:65535 -m addrtype --dst-type LOCAL -m conntrack ! --ctstate ESTABLISHED,RELATED -j DROP",
        "mangle IOGRID-VPN -i eth0 -p udp --dport 61001:65535 -m addrtype --dst-type LOCAL -m conntrack ! --ctstate ESTABLISHED,RELATED -j DROP",
        "nat IOGRID-VPN-IN -i iogrid-tun0 -j ACCEPT",
        "nat IOGRID-VPN -s 10.66.0.1/16 -o eth0 -p tcp -j MASQUERADE --to-ports 61001-65535",
        "nat IOGRID-VPN -s 10.66.0.1/16 -o eth0 -p udp -j MASQUERADE --to-ports 61001-65535",
        "nat IOGRID-VPN -s 10.66.0.1/16 -o eth0 -p icmp -j MASQUERADE",
        "filter IOGRID-VPN -i iogrid-tun0 -m conntrack --ctstate DNAT -j DROP",
        "filter IOGRID-VPN -i iogrid-tun0 -o eth0 -p tcp -m conntrack --ctstate ESTABLISHED --ctrepldstport 61001:65535 -j ACCEPT",
        "filter IOGRID-VPN -i eth0 -o iogrid-tun0 -p tcp -m conntrack --ctstate ESTABLISHED --ctrepldstport 61001:65535 -j ACCEPT",
        "filter IOGRID-VPN -i iogrid-tun0 -o eth0 -p udp -m conntrack --ctstate ESTABLISHED --ctrepldstport 61001:65535 -j ACCEPT",
        "filter IOGRID-VPN -i eth0 -o iogrid-tun0 -p udp -m conntrack --ctstate ESTABLISHED --ctrepldstport 61001:65535 -j ACCEPT",
        "filter IOGRID-VPN -i iogrid-tun0 -o eth0 -p icmp -m conntrack --ctstate ESTABLISHED,RELATED -j ACCEPT",
        "filter IOGRID-VPN -i eth0 -o iogrid-tun0 -p icmp -m conntrack --ctstate ESTABLISHED,RELATED -j ACCEPT",
        "filter IOGRID-VPN -i iogrid-tun0 -o eth0 -p tcp -m conntrack --ctstate NEW -j ACCEPT",
        "filter IOGRID-VPN -i iogrid-tun0 -o eth0 -p udp -m conntrack --ctstate NEW -j ACCEPT",
        "filter IOGRID-VPN -i iogrid-tun0 -o eth0 -p icmp -m conntrack --ctstate NEW -j ACCEPT",
        "filter IOGRID-VPN -i iogrid-tun0 -j DROP",
        "filter IOGRID-VPN -o iogrid-tun0 -j DROP",
    ];

    /// The owner's own rules, among them some that look like ours.
    const OWNERS: [&str; 5] = [
        "nat PREROUTING -p udp --dport 53 -j REDIRECT --to-ports 53",
        "filter FORWARD -i docker0 -j ACCEPT",
        "filter FORWARD -i iogrid-tun0 -o eth0 -p tcp -j ACCEPT",
        "nat POSTROUTING -s 172.17.0.0/16 -j MASQUERADE",
        "nat POSTROUTING -o eth0 -j MASQUERADE",
    ];

    const EARLIER: [&str; 3] = [
        "filter FORWARD -i eth0 -o iogrid-tun0 -m state --state RELATED,ESTABLISHED -j ACCEPT",
        "filter FORWARD -i iogrid-tun0 -o eth0 -j ACCEPT",
        "nat POSTROUTING -o eth0 -j MASQUERADE",
    ];

    fn set(rules: &[&str]) -> std::collections::BTreeSet<String> {
        rules.iter().map(|rule| (*rule).to_owned()).collect()
    }

    #[test]
    fn the_rules_are_exactly_these() {
        let machine = Machine::with(&[]);
        let _rules = machine.install("iogrid-tun0", "eth0").unwrap();
        assert_eq!(machine.rules(), OURS);
    }

    /// What other programs do to them; [`Firewall::set`] brings them back.
    #[test]
    fn rules_that_are_gone_or_not_first_do_not_stand() {
        let machine = Machine::with(&OWNERS);
        let mut rules = machine.install("iogrid-tun0", "eth0").unwrap();
        let ours = machine.rules();
        let changes = [
            "-t mangle -I PREROUTING 1 -j ACCEPT",
            "-t nat -I PREROUTING 1 -p tcp --dport 80 -j REDIRECT --to-ports 8080",
            "-t nat -I POSTROUTING 1 -o eth0 -j MASQUERADE",
            "-t filter -I INPUT 1 -i iogrid-tun0 -j ACCEPT",
            "-t filter -I FORWARD 1 -j DOCKER-USER",
            "-t nat -D POSTROUTING -j IOGRID-VPN",
            "-t nat -F IOGRID-VPN",
            "-t nat -F IOGRID-VPN-IN",
            "-t mangle -F IOGRID-VPN",
            "-t filter -D IOGRID-VPN -i iogrid-tun0 -j DROP",
            "-t filter -A IOGRID-VPN -j ACCEPT",
            "-t filter -I IOGRID-VPN 1 -j ACCEPT",
        ];
        for change in changes {
            assert_eq!(rules.stand(), Ok(true), "before {change}");
            machine.run(change).unwrap();
            assert_eq!(rules.stand(), Ok(false), "{change}");
            rules.set().unwrap();
        }
        // The owner's own come and go below ours.
        machine
            .run("-t filter -A FORWARD -i br0 -j ACCEPT")
            .unwrap();
        assert_eq!(rules.stand(), Ok(true));

        machine.flush();
        assert_eq!(rules.stand(), Ok(false));
        rules.set().unwrap();
        assert_eq!(machine.rules(), OURS);
        assert_eq!(ours.len(), OURS.len() + OWNERS.len());

        machine.break_at(Some("-t nat -S"));
        assert_eq!(rules.stand(), Err("broken".into()));
    }

    /// After that nothing counts as set, also not that nothing is there.
    #[test]
    fn rules_that_could_not_be_set_do_not_stand() {
        let machine = Machine::with(&[]);
        let mut rules = machine.install("iogrid-tun0", "eth0").unwrap();
        for broken in ["-N IOGRID", "--ctstate DNAT", "-I INPUT", "-t mangle -S"] {
            machine.break_at(Some(broken));
            assert!(rules.set().is_err(), "{broken}");
            machine.break_at(None);
            machine.flush();
            assert_eq!(rules.stand(), Ok(false), "{broken}");
        }
        rules.set().unwrap();
        assert_eq!(rules.stand(), Ok(true));
    }

    /// Another program puts its rule in front of ours each time.
    #[test]
    fn rules_that_are_not_first_at_once_are_not_set() {
        let machine = Machine::with(&[]);
        let other = machine.clone();
        let run = Box::new(move |command: &str| {
            let done = other.run(command);
            if command.contains("-I POSTROUTING") {
                let foreign = "-t nat -I POSTROUTING 1 -o eth0 -j MASQUERADE";
                other.run(foreign).unwrap();
            }
            done
        });
        let rules = Firewall::install_with(run, "iogrid-tun0", "eth0", "10.66.0.1/16");
        assert!(rules.is_err());
        assert_eq!(machine.rules(), ["nat POSTROUTING -o eth0 -j MASQUERADE"]);
    }

    #[test]
    fn ours_come_first_and_go_at_the_end_and_the_owners_stay() {
        let machine = Machine::with(&OWNERS);
        let rules = machine.install("iogrid-tun0", "eth0").unwrap();
        let now = machine.rules();
        for (call, (table, from, _)) in OURS.iter().zip(CALLS) {
            let of_chain = format!("{table} {from} ");
            let first = now.iter().find(|rule| rule.starts_with(&of_chain));
            assert_eq!(first.unwrap(), call);
        }
        assert_eq!(now.len(), OURS.len() + OWNERS.len());
        drop(rules);
        assert_eq!(machine.rules(), OWNERS);
        assert_eq!(machine.chains(), CALLS.len());
    }

    /// The daemon was killed; the WAN interface has another name since.
    #[test]
    fn what_a_killed_daemon_left_is_replaced() {
        let machine = Machine::with(&[]);
        std::mem::forget(machine.install("iogrid-tun0", "wlan0").unwrap());
        std::mem::forget(machine.install("iogrid-tun0", "wlan0").unwrap());
        // And something has called one of our chains twice.
        machine.run("-t filter -I INPUT 1 -j IOGRID-VPN").unwrap();
        let rules = machine.install("iogrid-tun0", "eth0").unwrap();
        assert_eq!(machine.rules(), OURS);
        drop(rules);
        assert!(machine.rules().is_empty());
    }

    #[test]
    fn an_update_from_an_earlier_version_leaves_none_of_its_rules() {
        // Newer versions of iptables may list the second one so.
        let listed = EARLIER[0].replace("-m state --state", "-m conntrack --ctstate");
        for back in [EARLIER[0], listed.as_str()] {
            let machine = Machine::with(&OWNERS[..4]);
            for rule in [back, EARLIER[1], EARLIER[2]] {
                let (table, rule) = rule.split_once(' ').unwrap();
                machine.run(&format!("-t {table} -A {rule}")).unwrap();
            }
            let rules = machine.install("iogrid-tun0", "wlan0").unwrap();
            let now: std::collections::BTreeSet<_> = machine.rules().into_iter().collect();
            assert!(now.is_disjoint(&set(&EARLIER)), "{now:?}");
            assert!(!now.contains(back));
            assert!(now.is_superset(&set(&OWNERS[..4])));
            drop(rules);
            assert_eq!(machine.rules(), OWNERS[..4]);
        }
    }

    #[test]
    fn a_command_that_fails_leaves_nothing_behind() {
        for broken in ["-N IOGRID", "--to-ports", "-I POSTROUTING", "addrtype"] {
            let machine = Machine::with(&OWNERS);
            machine.break_at(Some(broken));
            assert!(machine.install("iogrid-tun0", "eth0").is_err(), "{broken}");
            assert_eq!(machine.rules(), OWNERS, "{broken}");
            assert_eq!(machine.chains(), CALLS.len(), "{broken}");
        }
    }
}
