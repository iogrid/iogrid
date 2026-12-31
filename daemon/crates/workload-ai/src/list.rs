//! What may run natively: the programs, the models and the voices, each file with its size and its SHA-256.
//! Nobody can add to it from outside: it is compiled in, and a new entry is a new version of iogridd.
//!
//! Every model has a licence that lets anybody sell its answers; docs/operator/ai-models.md has the table.

use std::path::Path;
use std::time::Duration;

use iogrid_workload_program::OWN_AI;

/// A file of our releases.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub struct File {
    /// Its name there, and here.
    pub name: &'static str,
    /// Its length.
    pub bytes: u64,
    /// Its checksum, in hex.
    pub sha256: &'static str,
}

/// The programs, in one archive (`images/ai-mac/build.sh`).
#[derive(Debug)]
pub struct Pack {
    /// Its folder, and the release that has it.
    pub name: &'static str,
    /// The release that has the models. It is an older one when only a program has changed.
    pub models: &'static str,
    /// The archive.
    pub archive: File,
    /// The SHA-256 of `files.sha256` in it, which has that of every other file.
    pub files_sha256: &'static str,
}

/// The one that this version of iogridd starts.
pub const PACK: Pack = Pack {
    name: "ai-mac-4",
    models: "ai-mac-1",
    archive: File {
        name: "ai-mac-4.tar.gz",
        bytes: 27_757_873,
        sha256: "11aba76dfbeac697dcc8c016c4a1b573f4580203fc2631e9e3e1bc27671f94c4",
    },
    files_sha256: "084efe1bcca364186039b5f1b2583fe9d207faae70c8a97871bb05c00e86e15f",
};

/// What a model does. Each kind takes calls at one address.
#[derive(Debug, Clone, Copy, PartialEq, Eq, serde::Serialize, serde::Deserialize)]
#[serde(rename_all = "lowercase")]
pub enum Kind {
    /// Writes down what is said.
    Transcription,
    /// Speaks.
    Speech,
    /// Answers.
    Chat,
}

impl Kind {
    /// The address of its calls.
    pub fn path(self) -> &'static str {
        match self {
            Self::Transcription => "/v1/audio/transcriptions",
            Self::Speech => "/v1/audio/speech",
            Self::Chat => "/v1/chat/completions",
        }
    }

    /// The largest call: a little more than the door of ioGrid lets through.
    pub fn most(self) -> usize {
        match self {
            Self::Transcription => 26 << 20,
            Self::Speech => 64 << 10,
            Self::Chat => 9 << 20,
        }
    }

    /// A call that this Mac works on for longer is cut. The door waits 2 and 5 minutes, and this is a little less:
    /// or it would always be the door that gives up first, and nobody here would count that a program is silent.
    pub fn longest(self) -> Duration {
        Duration::from_secs(match self {
            Self::Transcription | Self::Speech => 110,
            Self::Chat => 290,
        })
    }
}

/// The longest sound that any Mac writes down in one call. A slower Mac takes a shorter one, by its own
/// measurement: [`Measured::longest_sound`](crate::measure::Measured::longest_sound).
pub const LONGEST_SOUND: Duration = Duration::from_secs(15 * 60);

/// How a Mac runs a model, by its own measurement.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub struct How {
    /// With the first half for the Neural Engine.
    pub neural: bool,
    /// The longest sound that it takes, in whole seconds.
    pub longest_sound: Duration,
}

impl Default for How {
    fn default() -> Self {
        Self {
            neural: false,
            longest_sound: LONGEST_SOUND,
        }
    }
}

/// One entry.
#[derive(Debug)]
pub struct Model {
    /// As customers call it.
    pub name: &'static str,
    /// What it does.
    pub kind: Kind,
    /// Its own files. A program whose model is in the pack has none.
    pub files: &'static [File],
    /// A first half for the Neural Engine, an archive that unpacks into one folder. It is used where this Mac
    /// has measured that it is faster with it.
    pub neural: Option<File>,
    /// The program and its arguments. `{pack}`, `{model}` and `{scratch}` are folders of iogridd, and `{longest}`
    /// is the longest sound; an order brings nothing into this line.
    pub command: &'static [&'static str],
    /// What it says on its standard error is ours: never a word of a customer.
    pub speaks: bool,
    /// Memory while it is loaded, in MiB: what the graphics chip and the processor share.
    pub memory_mib: u32,
    /// Its voices, the usual one first.
    pub voices: &'static [&'static str],
}

impl Model {
    /// What it works on here, as the answers of the door say it (docs/contracts/programs-v1.md, 6). It is how we
    /// start the program, and no proof of what the driver does.
    pub fn works_on(&self, neural: bool) -> &'static str {
        if neural {
            "neural-engine"
        } else {
            "graphics"
        }
    }

    /// The most memory that it may take before it is ended.
    pub fn memory_limit_mib(&self) -> u64 {
        u64::from(self.memory_mib) * 3 / 2
    }

    /// How an order names it.
    pub fn image(&self) -> String {
        format!("{OWN_AI}{}", self.name)
    }

    /// The command, with the folders of this Mac in it. The half for the Neural Engine always listens to 30
    /// seconds, and whisper.cpp would write past the end of its memory if it were told less: no `-fit` with it.
    pub fn command(&self, pack: &Path, model: &Path, scratch: &Path, how: How) -> Vec<String> {
        let folder = |p: &Path| p.to_string_lossy().into_owned();
        let longest = format!("{}s", how.longest_sound.as_secs());
        let (pack, model, scratch) = (folder(pack), folder(model), folder(scratch));
        let fill = |a: &&str| {
            a.replace("{pack}", &pack)
                .replace("{model}", &model)
                .replace("{scratch}", &scratch)
                .replace("{longest}", &longest)
        };
        let fits = |a: &&&str| !(how.neural && **a == "-fit");
        self.command.iter().filter(fits).map(fill).collect()
    }
}

/// The port and the path for ready of every order for a model, as the images have them.
pub const PORT: u16 = 8080;
/// See [`PORT`].
pub const READY: &str = "/health";
/// The socket of a program in its folder `{scratch}`.
pub const SOCKET: &str = "ai.sock";

/// The model of an order, by the name of its image.
pub fn of_image(image: &str) -> Option<&'static Model> {
    find(image.strip_prefix(OWN_AI)?)
}

/// The model with this name.
pub fn find(name: &str) -> Option<&'static Model> {
    MODELS.iter().find(|m| m.name == name)
}

/// The list. Which of them a Mac has, `run_ai.rs` in the core crate decides.
pub static MODELS: &[Model] = &[
    Model {
        name: "whisper-small.en",
        kind: Kind::Transcription,
        files: &[File {
            name: "ggml-small.en.bin",
            bytes: 487_614_201,
            sha256: "c6138d6d58ecc8322097e0f987c32f1be8bb0a18532a3f88f734d1bbf9c41e5d",
        }],
        neural: Some(File {
            name: "ggml-small.en-encoder.mlmodelc.zip",
            bytes: 162_952_446,
            sha256: "b2ef1c506378b825b4b4341979a93e1656b5d6c129f17114cfb8fb78aabc2f89",
        }),
        command: &[
            "{pack}/bin/ai-sound",
            "transcribe",
            "-longest",
            "{longest}",
            "-listen",
            "unix:{scratch}/ai.sock",
            "-at-once",
            "1",
            "-scratch",
            "{scratch}",
            "-ffmpeg",
            "{pack}/bin/ffmpeg",
            "-fit",
            "-warm",
            "{pack}/sample.wav",
            "--",
            "{pack}/bin/whisper-server",
            "--model",
            "{model}/ggml-small.en.bin",
            "--host",
            "{socket}",
            "--language",
            "en",
            "--beam-size",
            "5",
            "--best-of",
            "5",
            "--no-fallback",
            // Only the parts in which somebody speaks, and with a wide margin.
            "--vad",
            "--vad-model",
            "{pack}/bin/silero.bin",
            "--vad-min-silence-duration-ms",
            "500",
            "--vad-min-speech-duration-ms",
            "0",
            "--vad-speech-pad-ms",
            "400",
        ],
        speaks: true,
        // 1,635 MiB were in use in the first 50 seconds of a call with 15 minutes of sound; the limit is half as much again.
        memory_mib: 1400,
        voices: &[],
    },
    // It speaks with the graphics chip. Another voice or another model of audio.cpp is one more entry here, and one
    // more word in images/ai-mac/build.sh.
    Model {
        name: "zonos3-mini",
        kind: Kind::Speech,
        files: &[
            File {
                name: "backbone-ptq.gguf",
                bytes: 663_150_624,
                sha256: "66fceb6d73a8c30bde80249e4112bb308380ab7f3384fa11c8e4048115e4ceec",
            },
            File {
                name: "zac-keep2.gguf",
                bytes: 452_325_440,
                sha256: "834e5b70b88294afc3c702a478487e0664dcc6b574c16fc6167d72444aabeafd",
            },
            File {
                name: "spk-encoder.gguf",
                bytes: 45_385_728,
                sha256: "9539f340b70be246005403b9c254732e180e85e0b3c57fb1973f0d6bc6c59bdc",
            },
            File {
                name: "zonos3-savannah.codes.npy",
                bytes: 6_968,
                sha256: "f6e450fea8fa521c6be32b64fc61f48d6f9fd8301fe5759abd2315ce6ac946fb",
            },
            File {
                name: "zonos3-wyatt.codes.npy",
                bytes: 10_248,
                sha256: "7a854f9b66eefa9203a9f752c2a1ec808345b4d72ac34f8547ee776c58e4b72f",
            },
        ],
        neural: None,
        command: &[
            "{pack}/bin/ai-sound",
            "speak",
            "-listen",
            "unix:{scratch}/ai.sock",
            "-at-once",
            "1",
            "-scratch",
            "{scratch}",
            "-ffmpeg",
            "{pack}/bin/ffmpeg",
            "-voice-as",
            "reference_codes_file",
            "-rate",
            "44100",
            "-voice",
            "savannah={model}/zonos3-savannah.codes.npy",
            "-voice",
            "wyatt={model}/zonos3-wyatt.codes.npy",
            // The engine speaks far too quietly, each voice in its own way. So many decibels, measured (docs/operator/ai-models.md).
            "-louder",
            "savannah=13",
            "-louder",
            "wyatt=3.7",
            "--",
            "{pack}/bin/audiocpp_server",
            "--model",
            "{model}/backbone-ptq.gguf",
            "--family",
            "zonos3",
            "--model-id",
            "voice",
            "--mode",
            "streaming",
            "--backend",
            "metal",
            "--no-ui",
            "--host",
            "unix:{socket}",
        ],
        speaks: true,
        memory_mib: 2200,
        voices: &["savannah", "wyatt"],
    },
    // The fewest wrong words of all of them. It takes no hint: ai-sound sends the words before to its server as to
    // whisper's, and there they are left out.
    Model {
        name: "cohere-transcribe-2.0",
        kind: Kind::Transcription,
        files: &[File {
            name: "cohere-transcribe-2.0-Q8_0.gguf",
            bytes: 2_352_361_856,
            sha256: "5541edf296d1c2eac72aa299d653ad750dc1161c8986e1a3df560c3f1507d9ca",
        }],
        neural: None,
        command: &[
            "{pack}/bin/ai-sound",
            "transcribe",
            "-longest",
            "{longest}",
            "-listen",
            "unix:{scratch}/ai.sock",
            "-at-once",
            "1",
            "-scratch",
            "{scratch}",
            "-ffmpeg",
            "{pack}/bin/ffmpeg",
            "-warm",
            "{pack}/sample.wav",
            "--",
            "{pack}/bin/transcribe-server",
            "--model",
            "{model}/cohere-transcribe-2.0-Q8_0.gguf",
            "--host",
            "{socket}",
        ],
        speaks: true,
        memory_mib: 3000,
        voices: &[],
    },
    // In 5 bits: a third of the size, and as many words right. Without the half for the Neural Engine, which is
    // larger than all of this.
    Model {
        name: "whisper-large-v3",
        kind: Kind::Transcription,
        files: &[File {
            name: "ggml-large-v3-q5_0.bin",
            bytes: 1_081_140_203,
            sha256: "d75795ecff3f83b5faa89d1900604ad8c780abd5739fae406de19f23ecd98ad1",
        }],
        neural: None,
        command: &[
            "{pack}/bin/ai-sound",
            "transcribe",
            "-longest",
            "{longest}",
            "-listen",
            "unix:{scratch}/ai.sock",
            "-at-once",
            "1",
            "-scratch",
            "{scratch}",
            "-ffmpeg",
            "{pack}/bin/ffmpeg",
            "-warm",
            "{pack}/sample.wav",
            "--",
            "{pack}/bin/whisper-server",
            "--model",
            "{model}/ggml-large-v3-q5_0.bin",
            "--host",
            "{socket}",
        ],
        speaks: true,
        memory_mib: 2100,
        voices: &[],
    },
    Model {
        name: "whisper-large-v3-turbo",
        kind: Kind::Transcription,
        files: &[File {
            name: "ggml-large-v3-turbo.bin",
            bytes: 1_624_555_275,
            sha256: "1fc70f774d38eb169993ac391eea357ef47c88757ef72ee5943879b7e8e2bc69",
        }],
        neural: Some(File {
            name: "ggml-large-v3-turbo-encoder.mlmodelc.zip",
            bytes: 1_173_393_014,
            sha256: "84bedfe895bd7b5de6e8e89a0803dfc5addf8c0c5bc4c937451716bf7cf7988a",
        }),
        command: &[
            "{pack}/bin/ai-sound",
            "transcribe",
            "-longest",
            "{longest}",
            "-listen",
            "unix:{scratch}/ai.sock",
            "-at-once",
            "1",
            "-scratch",
            "{scratch}",
            "-ffmpeg",
            "{pack}/bin/ffmpeg",
            "-warm",
            "{pack}/sample.wav",
            "--",
            "{pack}/bin/whisper-server",
            "--model",
            "{model}/ggml-large-v3-turbo.bin",
            "--host",
            "{socket}",
        ],
        speaks: true,
        memory_mib: 2600,
        voices: &[],
    },
    Model {
        name: "gemma-4-e2b",
        kind: Kind::Chat,
        files: &[File {
            name: "gemma-4-E2B_q4_0-it.gguf",
            bytes: 3_349_516_256,
            sha256: "fa401b55b07ee70a54c6dae3903c783a6e65064312529ea57175cb5f8dec6634",
        }],
        neural: None,
        command: &[
            "{pack}/bin/llama-server",
            "--model",
            "{model}/gemma-4-E2B_q4_0-it.gguf",
            "--host",
            "{scratch}/ai.sock",
            "--alias",
            "gemma-4-e2b",
            "--ctx-size",
            "8192",
            "--parallel",
            "1",
            "--n-gpu-layers",
            "999",
            "--jinja",
            // The answer itself, and not first what the model says to itself.
            "--reasoning",
            "off",
            "--log-disable",
            "--no-slots",
            "--no-webui",
        ],
        speaks: false,
        memory_mib: 4000,
        voices: &[],
    },
    Model {
        name: "gemma-4-12b",
        kind: Kind::Chat,
        files: &[File {
            name: "gemma-4-12b-it-qat-q4_0.gguf",
            bytes: 6_975_879_296,
            sha256: "93567e57a8fe10b23569b9d9ec38cd005deedf71e29477c421a4b83f418a538b",
        }],
        neural: None,
        command: &[
            "{pack}/bin/llama-server",
            "--model",
            "{model}/gemma-4-12b-it-qat-q4_0.gguf",
            "--host",
            "{scratch}/ai.sock",
            "--alias",
            "gemma-4-12b",
            "--ctx-size",
            "16384",
            "--parallel",
            "1",
            "--n-gpu-layers",
            "999",
            "--jinja",
            // The answer itself, and not first what the model says to itself.
            "--reasoning",
            "off",
            "--log-disable",
            "--no-slots",
            "--no-webui",
        ],
        speaks: false,
        memory_mib: 9000,
        voices: &[],
    },
];

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn an_order_can_name_a_model_and_nothing_else() {
        for m in MODELS {
            assert!(std::ptr::eq(of_image(&m.image()).unwrap(), m));
        }
        for image in [
            "iogrid.org/ai/",
            "iogrid.org/ai/whisper",
            "iogrid.org/ai/whisper-small.en/..",
            "iogrid.org/ai/whisper-small.en --model /etc/passwd",
            "IOGRID.org/ai/zonos3-mini",
            "docker.io/library/busybox@sha256:00",
            "zonos3-mini",
            "",
        ] {
            assert!(of_image(image).is_none(), "{image}");
        }
    }

    #[test]
    fn every_entry_is_whole() {
        let hex = |s: &str| s.len() == 64 && s.bytes().all(|b| b.is_ascii_hexdigit());
        let mut names = std::collections::HashSet::new();
        for m in MODELS {
            assert!(names.insert(m.name), "{} is there twice", m.name);
            for f in m.files.iter().chain(&m.neural) {
                assert!(hex(f.sha256) && f.bytes > 0, "{f:?}");
                assert!(!f.name.contains('/') && !f.name.starts_with('.'), "{f:?}");
                assert!(names.insert(f.name), "{} is there twice", f.name);
            }
            let (pack, model, scratch) = ("/p".as_ref(), "/m".as_ref(), "/s".as_ref());
            let how = How {
                neural: true,
                longest_sound: Duration::from_secs(150),
            };
            let command = m.command(pack, model, scratch, How::default());
            let neural = m.command(pack, model, scratch, how);
            assert!(!neural.contains(&"-fit".to_string()));
            let longest = |c: &[String]| {
                let at = c.iter().position(|a| a == "-longest")?;
                Some(c[at + 1].clone())
            };
            let hears = m.kind == Kind::Transcription;
            assert_eq!(longest(&command), hears.then(|| "900s".into()));
            assert_eq!(longest(&neural), hears.then(|| "150s".into()));
            assert!(command[0].starts_with("/p/"), "{command:?}");
            // `{socket}` is for ai-sound.
            let gaps = command
                .iter()
                .filter(|a| a.replace("{socket}", "").contains('{'));
            assert_eq!(gaps.count(), 0, "{command:?}");
            assert!(command.iter().any(|a| a.ends_with("/s/ai.sock")));
            // Those that no argument names lie beside the first one, and the program finds them there.
            if let Some(f) = m.files.first() {
                assert!(command.contains(&format!("/m/{}", f.name)), "{command:?}");
            }
            assert_eq!(m.voices.is_empty(), m.kind != Kind::Speech, "{}", m.name);
            for v in m.voices {
                let file = command
                    .iter()
                    .find_map(|a| a.strip_prefix(&format!("{v}=")));
                let file = file.unwrap_or_else(|| panic!("{v} has no file"));
                let ours = |f: &File| file == format!("/m/{}", f.name);
                assert!(file.starts_with("/p/") || m.files.iter().any(ours), "{v}");
            }
            // Only our own program for sound may say something: it has no word of a customer in it.
            assert_eq!(m.speaks, command[0] == "/p/bin/ai-sound");
        }
        assert!(PACK.archive.name.starts_with(PACK.name));
        assert!(hex(PACK.archive.sha256) && hex(PACK.files_sha256));
    }

    /// These recordings are for non-commercial use only.
    #[test]
    fn a_voice_that_may_not_be_sold_is_not_here() {
        let all: Vec<&str> = MODELS.iter().flat_map(|m| m.command).copied().collect();
        for word in ["hfc_female", "hfc_male", "lessac", "ryan", "vctk"] {
            assert!(!all.iter().any(|a| a.contains(word)), "{word}");
        }
    }
}
