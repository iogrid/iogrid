//! The user of an image that a program is, read from the tables of that image.

/// Numbers of a user, and his home.
#[derive(Debug, Clone, Default, PartialEq, Eq)]
pub struct User {
    /// His number.
    pub uid: u32,
    /// That of his group.
    pub gid: u32,
    /// His other groups.
    pub groups: Vec<u32>,
    /// The folder.
    pub home: String,
}

/// `name`, `7`, `name:group`, `7:8`, as images say it. Nothing: root of the image, which has no rights on this
/// computer. `people` is its `/etc/passwd` and `groups` its `/etc/group`; empty if there is none. An error is
/// one of the image.
pub fn find(said: &str, people: &str, groups: &str) -> Result<User, String> {
    let (user, group) = match said.split_once(':') {
        Some((user, group)) => (user, Some(group).filter(|g| !g.is_empty())),
        None => (said, None),
    };
    let user = if user.is_empty() { "0" } else { user };
    let number = user.parse::<u32>().ok();
    // name:x:uid:gid:words:home:shell
    let line = people.lines().map(|l| l.split(':').collect::<Vec<_>>());
    let line = line.into_iter().find(|l| {
        let uid = l.get(2).and_then(|n| n.parse::<u32>().ok());
        l.len() >= 6
            && uid.is_some()
            && if number.is_some() {
                uid == number
            } else {
                l[0] == user
            }
    });
    let known = line.map(|l| {
        let number = |n: &str| n.parse().unwrap_or(0);
        (
            l[0].to_string(),
            number(l[2]),
            number(l[3]),
            l[5].to_string(),
        )
    });
    let (name, uid, own_group, home) = match (known, number) {
        (Some(known), _) => known,
        (None, Some(uid)) => (String::new(), uid, 0, "/".into()),
        (None, None) => return Err(format!("the image has no user {}", short(user))),
    };
    // name:x:gid:people
    let groups = || groups.lines().map(|l| l.split(':').collect::<Vec<_>>());
    if let Some(group) = group {
        let known = groups().find(|l| l.len() >= 3 && l[0] == group);
        let gid = group.parse().ok();
        let gid = gid
            .or(known.and_then(|l| l[2].parse().ok()))
            .ok_or_else(|| format!("the image has no group {}", short(group)))?;
        return Ok(User {
            uid,
            gid,
            groups: Vec::new(),
            home,
        });
    }
    let is_in = |l: &Vec<&str>| {
        l.len() >= 4 && !name.is_empty() && l[3].split(',').any(|n| n.trim() == name)
    };
    let more = groups().filter(is_in).filter_map(|l| l[2].parse().ok());
    Ok(User {
        uid,
        gid: own_group,
        groups: more.filter(|g| *g != own_group).collect(),
        home: if home.is_empty() { "/".into() } else { home },
    })
}

fn short(word: &str) -> String {
    word.chars().take(40).collect()
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn a_user_is_the_one_of_the_image() {
        let people = "root:x:0:0:root:/root:/bin/sh\nweb:x:101:102:w:/srv:/bin/sh\n";
        let groups = "web:x:102:\nlogs:x:7:other,web\nroot:x:0:\n";
        for (said, uid, gid, others, home) in [
            ("", 0, 0, vec![], "/root"),
            ("web", 101, 102, vec![7], "/srv"),
            ("101", 101, 102, vec![7], "/srv"),
            ("web:logs", 101, 7, vec![], "/srv"),
            ("5000:6", 5000, 6, vec![], "/"),
            ("5000", 5000, 0, vec![], "/"),
        ] {
            let user = find(said, people, groups).unwrap();
            assert_eq!((user.uid, user.gid), (uid, gid), "{said}");
            assert_eq!((user.groups, user.home.as_str()), (others, home), "{said}");
        }
        for nobody in ["ghost", "web:ghosts"] {
            assert!(find(nobody, people, groups).is_err(), "{nobody}");
        }
        assert_eq!(find("", "", "").unwrap().home, "/");
    }
}
