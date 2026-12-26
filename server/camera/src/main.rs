//! Reads one camera over RTSP and writes every frame to stdout the moment it is complete, unchanged.
//! The address comes on stdin, because it holds the password and other users of the machine can see arguments.
//!
//! Output: one line of JSON about the streams, then messages in big-endian order: a kind (`V` picture,
//! `A` sound), the time in 1/90000 s (i64), the length (u32) and the data. A picture is H.264 or H.265 with
//! 4-byte lengths, and whole pictures carry their parameters. The server reads this in camera.go.

use std::io::Write;
use std::process::ExitCode;
use std::time::{Duration, Instant};

use futures::StreamExt;
use retina::client::{
    Credentials, InitialTimestampPolicy, PlayOptions, Session, SessionOptions, SetupOptions,
};
use retina::codec::{CodecItem, FrameFormat, ParameterSetInsertion, ParametersRef};

const PATIENCE: Duration = Duration::from_secs(10);

/// Why there is no picture. The numbers are exit codes that camera.go knows.
enum Failure {
    Refused = 2,     // asking again would lock the account
    Unreachable = 3, // no camera there, or it went away
    Other = 4,       // something this program does not understand; ffmpeg may
}

type Outcome<T> = Result<T, (Failure, String)>;

fn main() -> ExitCode {
    let runtime = tokio::runtime::Builder::new_current_thread().enable_all().build().expect("runtime");
    let (failure, why) = match runtime.block_on(run()) {
        Ok(never) => match never {},
        Err(e) => e,
    };
    eprintln!("{}", why.lines().next().unwrap_or_default());
    ExitCode::from(failure as u8)
}

fn told(e: retina::Error) -> (Failure, String) {
    let why = e.to_string();
    let failure = match e.status_code() {
        Some(401 | 403) => Failure::Refused,
        None if why.starts_with("Unable to connect") => Failure::Unreachable,
        _ => Failure::Other,
    };
    (failure, why)
}

async fn within<T>(work: impl Future<Output = Result<T, retina::Error>>) -> Outcome<T> {
    match tokio::time::timeout(PATIENCE, work).await {
        Ok(done) => done.map_err(told),
        Err(_) => Err((Failure::Unreachable, "the camera does not answer".into())),
    }
}

async fn run() -> Outcome<std::convert::Infallible> {
    let bad = |why: &str| (Failure::Other, why.to_string());
    let mut line = String::new();
    std::io::stdin().read_line(&mut line).map_err(|e| bad(&e.to_string()))?;
    let mut address = url::Url::parse(line.trim()).map_err(|_| bad("bad address"))?;
    let creds = (!address.username().is_empty()).then(|| Credentials {
        username: plain(address.username()),
        password: plain(address.password().unwrap_or_default()),
    });
    let _ = address.set_username("");
    let _ = address.set_password(None);

    let mut session = within(Session::describe(address, SessionOptions::default().creds(creds))).await?;
    let find = |media: &str, known: &[&str]| {
        session.streams().iter().position(|s| s.media() == media && known.contains(&s.encoding_name()))
    };
    let video = find("video", &["h264", "h265"]).ok_or_else(|| bad("no H.264 or H.265 video"))?;
    let audio = find("audio", &["mpeg4-generic", "pcma", "pcmu"]);

    let codec = session.streams()[video].encoding_name().to_string();
    let mut about = format!(r#"{{"video":"{codec}""#);
    let mut sound = None;
    if let Some(i) = audio {
        let s = &session.streams()[i];
        let config = match s.parameters() {
            Some(ParametersRef::Audio(p)) => p.extra_data().iter().map(|b| format!("{b:02x}")).collect(),
            _ => String::new(),
        };
        let aac = s.encoding_name() == "mpeg4-generic";
        if !aac || !config.is_empty() {
            sound = audio;
            about += &format!(
                r#","audio":"{}","rate":{},"channels":{},"config":"{config}""#,
                if aac { "aac" } else { s.encoding_name() },
                s.clock_rate_hz(),
                s.channels().map_or(1, |n| n.get()),
            );
        }
    }
    about += "}\n";
    let speaks = session.streams().iter().any(|s| s.media() == "audio");
    if speaks && sound.is_none() {
        return Err(bad("sound in another format")); // ffmpeg is slower, but keeps it
    }

    let mut format = FrameFormat::MP4; // lengths and bare AAC, which is what the server sends on
    format.parameter_set_insertion = ParameterSetInsertion::EachKeyFrame;
    for i in [Some(video), sound].into_iter().flatten() {
        within(session.setup(i, SetupOptions::default().frame_format(format))).await?;
    }
    // Many cameras leave out or get wrong the start time that ties sound to picture, so each starts when it arrives.
    let play = PlayOptions::default().initial_timestamp(InitialTimestampPolicy::Ignore);
    let mut frames = within(session.play(play)).await?.demuxed().map_err(told)?;

    let gone = |e: std::io::Error| (Failure::Unreachable, e.to_string());
    let mut out = std::io::stdout().lock();
    out.write_all(about.as_bytes()).and_then(|()| out.flush()).map_err(gone)?;

    let began = Instant::now();
    let mut starts = [None::<i64>; 2]; // of picture and sound, against the clock
    let mut message = Vec::new();
    let mut seen = Instant::now(); // sound alone is no sign of life
    loop {
        let left = PATIENCE.saturating_sub(seen.elapsed());
        let item = match tokio::time::timeout(left, frames.next()).await {
            Err(_) => return Err((Failure::Unreachable, "the picture stopped".into())),
            Ok(None) => return Err((Failure::Unreachable, "the camera ended the stream".into())),
            Ok(Some(item)) => item.map_err(told)?,
        };
        let (kind, at, data) = match &item {
            CodecItem::VideoFrame(f) => (b'V', f.timestamp(), f.data()),
            CodecItem::AudioFrame(f) => (b'A', f.timestamp(), f.data()),
            _ => continue,
        };
        if kind == b'V' {
            seen = Instant::now();
        }
        let time = (i128::from(at.elapsed()) * 90_000 / i128::from(at.clock_rate().get())) as i64;
        let start = starts[usize::from(kind == b'A')].get_or_insert_with(|| (began.elapsed().as_micros() * 9 / 100) as i64 - time);
        message.clear();
        message.push(kind);
        message.extend_from_slice(&(time + *start).to_be_bytes());
        message.extend_from_slice(&(data.len() as u32).to_be_bytes());
        message.extend_from_slice(data);
        out.write_all(&message).and_then(|()| out.flush()).map_err(gone)?; // one write: the server wakes once per frame
    }
}

/// Undoes the escaping that an address needs.
fn plain(escaped: &str) -> String {
    let (mut out, bytes) = (Vec::new(), escaped.as_bytes());
    let mut i = 0;
    while i < bytes.len() {
        let code = (bytes[i] == b'%').then(|| escaped.get(i + 1..i + 3)).flatten().and_then(|h| u8::from_str_radix(h, 16).ok());
        out.push(code.unwrap_or(bytes[i]));
        i += if code.is_some() { 3 } else { 1 };
    }
    String::from_utf8_lossy(&out).into_owned()
}

#[cfg(test)]
mod tests {
    #[test]
    fn passwords_come_back_as_typed() {
        for (escaped, want) in [("s3cret&", "s3cret&"), ("a%40b%2Fc%25", "a@b/c%"), ("%E1%BB%95", "ổ"), ("100%", "100%"), ("%zz", "%zz")] {
            assert_eq!(super::plain(escaped), want);
        }
    }
}
