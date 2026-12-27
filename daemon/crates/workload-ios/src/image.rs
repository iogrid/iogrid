//! What the owner of a Mac can do with its images himself: `iogridd ios-image`.

use std::path::Path;

use crate::images::{Broken, Image, Images, Job};
use crate::make::Xcode;
use crate::platform::Platform;
use crate::Settings;

/// Make the image with the Xcode of this Mac, or go on with the one that was begun.
/// `say` gets each thing that is done.
pub async fn make(
    settings: &Settings,
    xcode: Option<&Path>,
    say: impl Fn(&str) + Send + Sync + Clone + 'static,
) -> Result<(), String> {
    settings.host.most_vms()?;
    let images = Images::new(settings);
    let app = xcode.unwrap_or(&settings.tools.xcode);
    let xcode = Xcode::of_this_mac(&images, app).await?;
    let here = images.here();
    if let Some(there) = here.iter().find(|i| i.record.is_of(&xcode)) {
        say(&format!("it is here already: {}", line(&images, there)));
        return Ok(());
    }
    run(&images, &Job::Make(xcode), say).await
}

/// Fetch the ready-made image for a version of Xcode.
pub async fn fetch(
    settings: &Settings,
    version: &str,
    say: impl Fn(&str) + Send + Sync + Clone + 'static,
) -> Result<(), String> {
    settings.host.most_vms()?;
    let images = Images::new(settings);
    match images.fetch(version)? {
        Some(job) => run(&images, &job, say).await,
        None => {
            say(&format!("the image for Xcode {version} is here already"));
            Ok(())
        }
    }
}

/// Do a job, again and again as long as that brings something.
async fn run(
    images: &Images,
    job: &Job,
    say: impl Fn(&str) + Send + Sync + Clone + 'static,
) -> Result<(), String> {
    loop {
        match images.run(job, say.clone()).await {
            Ok(image) => {
                say(&line(images, &image));
                if !image.record.cold || images.room_for(job).await.is_err() {
                    return Ok(());
                }
                // It is good for builds. A copy gets the first start of the iPhone.
            }
            // It has said why, and how long this is.
            Err(Broken::Off(_)) if images.pauses(job) => {
                tokio::time::sleep(images.pause_left(job)).await;
            }
            Err(broken) => return Err(broken.why().to_string()),
        }
    }
}

/// The images that are here, and what is going on.
pub async fn list(settings: &Settings) -> Vec<String> {
    let images = Images::new(settings);
    let mut lines = Vec::new();
    let xcode = Xcode::of_this_mac(&images, &settings.tools.xcode).await;
    let build = xcode.map(|x| x.build).unwrap_or_default();
    for image in images.here() {
        let line = line(&images, &image);
        // One of another Xcode stays as it is.
        let is_ours = image.record.platform == Platform::Android || image.record.build == build;
        lines.push(if image.record.is_older() && is_ours {
            line + "; builds use it until this Mac has made a newer one"
        } else {
            line
        });
    }
    if lines.is_empty() {
        lines.push("no image is here".into());
    }
    let tries = images.pausing(Platform::Android);
    lines.extend(
        tries
            .iter()
            .map(|why| format!("the last try for Android: {why}")),
    );
    let tries = images.pausing(Platform::Ios);
    if let Some(job) = images.job() {
        lines.push(format!("now: {job}"));
    } else if !tries.is_empty() {
        lines.extend(tries.iter().map(|why| format!("the last try: {why}")));
    } else if let Some(why) = images.stays_older().await {
        lines.push(format!("no newer one can be made: {why}"));
    }
    lines
}

/// Make the image for Android, or go on with the one that was begun. The owner's word is
/// enough: it does not matter whether this Mac takes such builds now.
pub async fn make_android(
    settings: &Settings,
    say: impl Fn(&str) + Send + Sync + Clone + 'static,
) -> Result<(), String> {
    settings.host.carries_a_phone()?;
    let images = Images::new(settings);
    match images.wanted(Platform::Android).await? {
        Some(job) => run(&images, &job, say).await,
        None if images.here().iter().any(|i| Job::Android.brings(i)) => {
            say("the image for Android is here already");
            Ok(())
        }
        // An older one is here, and there is too little space for a new one: that says how much.
        None => run(&images, &Job::Android, say).await,
    }
}

/// What `delete` calls the images for Android.
const ANDROID: &str = "android";

/// Delete the images for a version of Xcode, those for `android`, or all.
pub async fn delete(settings: &Settings, version: Option<&str>) -> Result<Vec<String>, String> {
    let images = Images::new(settings);
    let mut deleted = Vec::new();
    for image in images.here() {
        let name = match image.record.platform {
            Platform::Ios => &image.record.xcode,
            Platform::Android => ANDROID,
        };
        if version.is_none_or(|v| v == name) {
            images.delete(&image.name).await?;
            deleted.push(format!("deleted: {}", line(&images, &image)));
        }
    }
    if deleted.is_empty() {
        return Err("there is no such image here".into());
    }
    Ok(deleted)
}

fn line(images: &Images, image: &Image) -> String {
    let r = &image.record;
    let what = if r.platform == Platform::Android {
        let recipe = r.android_recipe.max(1);
        format!("Android (recipe {recipe}), made here from {}", r.from)
    } else if r.made_here() {
        format!(
            "Xcode {} ({}), {}, macOS {}, made here from {}",
            r.xcode, r.build, r.runtime, r.macos, r.from
        )
    } else {
        format!("Xcode {}, {}", r.xcode, r.from)
    };
    let folder = images.vm(&image.name);
    let known = [r.slow_words(), r.pods_words()].into_iter().flatten();
    let known: String = known.map(|w| format!("; {w}")).collect();
    format!("{what}: {} GB in {}{known}", r.gb, folder.display())
}
