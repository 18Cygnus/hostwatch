use std::{
    collections::BTreeMap,
    fmt::Write as _,
    fs::{self, File},
    io::BufWriter,
    path::Path,
};

use anyhow::{Context, Result, ensure};
use serde::Deserialize;

type Faults = Vec<(&'static str, String)>;

const LIMITS: &str = include_str!("../../compare/limits.toml");
pub const RULES: [&str; 5] = ["pixels", "text", "boxes", "tree", "tabs"];

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
struct Limits {
    channel_levels: u8,
    differing_percent: f64,
    text_margin_px: f64,
    line_start_px: f64,
    line_width_percent: f64,
    line_width_floor_px: f64,
    same_line_px: f64,
    join_gap_px: f64,
    space_px: f64,
    box_px: f64,
    ignored_roles: Vec<String>,
}

#[derive(Deserialize, Clone, Copy)]
struct Rect {
    x: f64,
    y: f64,
    w: f64,
    h: f64,
}

impl Rect {
    fn middle(self) -> f64 {
        self.y + self.h / 2.0
    }

    fn distance(self, other: Rect) -> f64 {
        (self.x - other.x).abs() + (self.middle() - other.middle()).abs()
    }
}

#[derive(Deserialize, Clone)]
struct Words {
    text: String,
    #[serde(flatten)]
    at: Rect,
}

#[derive(Deserialize, Clone)]
struct Named {
    key: String,
    #[serde(flatten)]
    at: Rect,
}

#[derive(Deserialize, PartialEq)]
struct Node {
    role: String,
    name: String,
    state: String,
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
struct Element {
    rect: [f64; 4],
    key: Option<String>,
    text: Option<String>,
    text_size: Option<[f64; 2]>,
}

#[derive(Deserialize)]
struct Page {
    scale: f64,
    lines: Option<Vec<Words>>,
    boxes: Option<Vec<Named>>,
    tree: Option<Vec<Node>>,
    tabs: Option<Vec<String>>,
    elements: Option<Vec<Element>>,
}

impl Page {
    fn read(path: &Path) -> Result<Self> {
        let text = fs::read_to_string(path).with_context(|| format!("{}", path.display()))?;
        let mut page: Page =
            serde_json::from_str(&text).with_context(|| format!("{}", path.display()))?;
        if let Some(elements) = page.elements.take() {
            let rect = |[x, y, w, h]: [f64; 4]| Rect { x, y, w, h };
            let lines = elements.iter().filter_map(|e| {
                let mut at = rect(e.rect);
                at.w = e.text_size.map_or(at.w, |size| size[0]);
                e.text.clone().map(|text| Words { text, at })
            });
            page.lines = Some(lines.collect());
            let boxes = elements.iter().filter_map(|e| {
                let at = rect(e.rect);
                e.key.clone().map(|key| Named { key, at })
            });
            page.boxes = Some(boxes.collect());
        }
        Ok(page)
    }
}

struct Picture {
    width: usize,
    height: usize,
    rgb: Vec<u8>,
}

impl Picture {
    fn read(path: &Path) -> Result<Self> {
        let file = File::open(path).with_context(|| format!("{}", path.display()))?;
        let mut decoder = png::Decoder::new(std::io::BufReader::new(file));
        decoder.set_transformations(png::Transformations::normalize_to_color8());
        let mut reader = decoder.read_info()?;
        let mut data = vec![0; reader.output_buffer_size().context("picture too large")?];
        let frame = reader.next_frame(&mut data)?;
        let channels = frame.color_type.samples();
        let pixels = data[..frame.buffer_size()].chunks_exact(channels);
        let rgb = match channels {
            1 | 2 => pixels.flat_map(|p| [p[0]; 3]).collect(),
            _ => pixels.flat_map(|p| [p[0], p[1], p[2]]).collect(),
        };
        Ok(Self {
            width: frame.width as usize,
            height: frame.height as usize,
            rgb,
        })
    }

    fn write(&self, path: &Path) -> Result<()> {
        let file = BufWriter::new(File::create(path)?);
        let mut encoder = png::Encoder::new(file, self.width as u32, self.height as u32);
        encoder.set_color(png::ColorType::Rgb);
        encoder.write_header()?.write_image_data(&self.rgb)?;
        Ok(())
    }
}

fn pixels(
    limits: &Limits,
    web: &Picture,
    app: &Picture,
    text: &[Rect],
    scale: f64,
) -> (f64, Picture) {
    let (width, height) = (web.width, web.height);
    let mut masked = vec![false; width * height];
    for rect in text {
        let edge = |v: f64, most: usize| ((v * scale).max(0.0) as usize).min(most);
        let margin = limits.text_margin_px;
        let (left, right) = (rect.x - margin, rect.x + rect.w + margin);
        for y in edge(rect.y - margin, height)..edge(rect.y + rect.h + margin + 0.5, height) {
            masked[y * width..][edge(left, width)..edge(right + 0.5, width)].fill(true);
        }
    }
    let mut side = Picture {
        width: width * 3,
        height,
        rgb: Vec::with_capacity(web.rgb.len() * 3),
    };
    let (mut counted, mut differing) = (0u32, 0u32);
    for y in 0..height {
        let row = y * width * 3..(y + 1) * width * 3;
        side.rgb.extend_from_slice(&web.rgb[row.clone()]);
        side.rgb.extend_from_slice(&app.rgb[row.clone()]);
        for x in 0..width {
            let at = row.start + x * 3;
            let (a, b) = (&web.rgb[at..at + 3], &app.rgb[at..at + 3]);
            let off = a
                .iter()
                .zip(b)
                .any(|(a, b)| a.abs_diff(*b) > limits.channel_levels);
            let outside = !masked[y * width + x];
            counted += u32::from(outside);
            differing += u32::from(outside && off);
            side.rgb.extend(match (outside && off, outside) {
                (true, _) => [255, 0, 0],
                (false, true) => [a[0] / 2, a[1] / 2, a[2] / 2],
                (false, false) => [0, 0, 128],
            });
        }
    }
    (
        f64::from(differing) * 100.0 / f64::from(counted.max(1)),
        side,
    )
}

fn joined(limits: &Limits, mut parts: Vec<Words>) -> Vec<Words> {
    parts.sort_by(|a, b| a.at.x.total_cmp(&b.at.x));
    let mut lines: Vec<Words> = Vec::new();
    for part in parts {
        let next_to = lines.iter_mut().find(|line| {
            (line.at.middle() - part.at.middle()).abs() <= limits.same_line_px
                && part.at.x - (line.at.x + line.at.w) <= limits.join_gap_px
        });
        match next_to {
            Some(line) => {
                if part.at.x - (line.at.x + line.at.w) > limits.space_px {
                    line.text.push(' ');
                }
                line.text.push_str(&part.text);
                line.at.w = line.at.w.max(part.at.x + part.at.w - line.at.x);
            }
            None => lines.push(part),
        }
    }
    for line in &mut lines {
        line.text = line.text.split_whitespace().collect::<Vec<_>>().join(" ");
    }
    lines.sort_by(|a, b| a.at.y.total_cmp(&b.at.y).then(a.at.x.total_cmp(&b.at.x)));
    lines
}

fn text(limits: &Limits, web: Vec<Words>, app: Vec<Words>) -> Vec<String> {
    let mut left = joined(limits, app);
    let (mut faults, mut unmatched) = (Vec::new(), Vec::new());
    for line in joined(limits, web) {
        let same = (0..left.len())
            .filter(|&i| left[i].text == line.text)
            .min_by(|&a, &b| {
                let far = |i: usize| left[i].at.distance(line.at);
                far(a).total_cmp(&far(b))
            });
        let Some(found) = same.map(|i| left.remove(i)) else {
            unmatched.push(line);
            continue;
        };
        let (dx, dy) = (found.at.x - line.at.x, found.at.middle() - line.at.middle());
        if dx.abs() > limits.line_start_px || dy.abs() > limits.line_start_px {
            faults.push(format!(
                "text “{}” starts {dx:+.1}, {dy:+.1} px away",
                line.text
            ));
        }
        let most = (line.at.w * limits.line_width_percent / 100.0).max(limits.line_width_floor_px);
        if (found.at.w - line.at.w).abs() > most {
            faults.push(format!(
                "text “{}” is {:.1} px wide, the web {:.1}",
                line.text, found.at.w, line.at.w
            ));
        }
    }
    for line in unmatched {
        let there = left
            .iter()
            .position(|other| other.at.distance(line.at) <= 8.0);
        faults.push(match there.map(|i| left.remove(i)) {
            Some(other) => format!("changed text: web “{}”, app “{}”", line.text, other.text),
            None => format!("missing text “{}”", line.text),
        });
    }
    faults.extend(
        left.iter()
            .map(|line| format!("extra text “{}”", line.text)),
    );
    faults
}

fn boxes(limits: &Limits, web: &[Named], app: &[Named]) -> Vec<String> {
    let mut left: BTreeMap<&str, Rect> = app.iter().map(|b| (b.key.as_str(), b.at)).collect();
    let mut faults = Vec::new();
    for wanted in web {
        let Some(found) = left.remove(wanted.key.as_str()) else {
            faults.push(format!("missing control `{}`", wanted.key));
            continue;
        };
        let (a, b) = (wanted.at, found);
        let moved = (b.x - a.x).abs().max((b.y - a.y).abs());
        if moved > limits.box_px {
            faults.push(format!("box `{}` moved {moved:.1} px", wanted.key));
        }
        let resized = (b.w - a.w).abs().max((b.h - a.h).abs());
        if resized > limits.box_px {
            faults.push(format!("box `{}` resized by {resized:.1} px", wanted.key));
        }
    }
    faults.extend(left.keys().map(|key| format!("extra control `{key}`")));
    faults
}

fn tree(limits: &Limits, web: &[Node], app: &[Node]) -> Vec<String> {
    let kept = |nodes: &[Node]| -> Vec<String> {
        let named = nodes
            .iter()
            .filter(|n| !limits.ignored_roles.contains(&n.role));
        named
            .map(|n| format!("{} “{}” {}", n.role, n.name, n.state))
            .collect()
    };
    let (web, app) = (kept(web), kept(app));
    let mut extra = app.clone();
    let mut faults = Vec::new();
    for node in &web {
        match extra.iter().position(|other| other == node) {
            Some(i) => drop(extra.remove(i)),
            None => faults.push(format!("screen reader misses {node}")),
        }
    }
    faults.extend(
        extra
            .iter()
            .map(|node| format!("screen reader also gets {node}")),
    );
    if faults.is_empty()
        && let Some((a, b)) = web.iter().zip(&app).find(|(a, b)| a != b)
    {
        faults.push(format!("screen reader order differs: web {a}, app {b}"));
    }
    faults
}

fn tabs(web: &[String], app: &[String]) -> Vec<String> {
    let stop = (0..web.len().max(app.len())).find(|&i| web.get(i) != app.get(i));
    let named = |list: &[String], i: usize| list.get(i).cloned().unwrap_or("nothing".into());
    stop.map(|i| {
        format!(
            "tab order differs at stop {}: web `{}`, app `{}`",
            i + 1,
            named(web, i),
            named(app, i)
        )
    })
    .into_iter()
    .collect()
}

fn one(
    limits: &Limits,
    web: &Path,
    app: &Path,
    name: &str,
    only: &[&str],
) -> Result<(Option<f64>, Faults)> {
    let [json, png] = ["json", "png"].map(|kind| format!("{name}.{kind}"));
    let (wanted, found) = (Page::read(&web.join(&json))?, Page::read(&app.join(&json))?);
    let mut faults = Vec::new();
    let mut percent = None;
    for rule in RULES.into_iter().filter(|rule| only.contains(rule)) {
        let said = match rule {
            "pixels" => {
                let (a, b) = (
                    Picture::read(&web.join(&png))?,
                    Picture::read(&app.join(&png))?,
                );
                if (a.width, a.height) != (b.width, b.height) {
                    vec![format!(
                        "picture is {}×{}, the web {}×{}",
                        b.width, b.height, a.width, a.height
                    )]
                } else {
                    let lines = wanted.lines.iter().chain(&found.lines).flatten();
                    let text: Vec<Rect> = lines.map(|line| line.at).collect();
                    let (differing, side) = pixels(limits, &a, &b, &text, wanted.scale);
                    percent = Some(differing);
                    if differing > limits.differing_percent {
                        let folder = app.join("failed");
                        fs::create_dir_all(&folder)?;
                        side.write(&folder.join(&png))?;
                        vec![format!("{differing:.2}% of the pixels outside text differ")]
                    } else {
                        Vec::new()
                    }
                }
            }
            "text" => match (&wanted.lines, &found.lines) {
                (Some(a), Some(b)) => text(limits, a.clone(), b.clone()),
                _ => vec!["no text lines to compare".into()],
            },
            "boxes" => match (&wanted.boxes, &found.boxes) {
                (Some(a), Some(b)) => boxes(limits, a, b),
                _ => vec!["no boxes to compare".into()],
            },
            "tree" => match (&wanted.tree, &found.tree) {
                (Some(a), Some(b)) => tree(limits, a, b),
                _ => vec!["no accessibility tree to compare".into()],
            },
            _ => match (&wanted.tabs, &found.tabs) {
                (Some(a), Some(b)) => tabs(a, b),
                _ => vec!["no tab order to compare".into()],
            },
        };
        faults.extend(said.into_iter().map(|fault| (rule, fault)));
    }
    Ok((percent, faults))
}

pub fn compare(web: &Path, app: &Path, only: &[&str]) -> Result<(String, bool)> {
    let limits: Limits = toml::from_str(LIMITS)?;
    ensure!(
        !only.is_empty() && only.iter().all(|rule| RULES.contains(rule)),
        "the rules are {}",
        RULES.join(", ")
    );
    let mut names = Vec::new();
    for entry in fs::read_dir(web).with_context(|| format!("{}", web.display()))? {
        let path = entry?.path();
        if path.extension().is_some_and(|kind| kind == "json") {
            names.extend(path.file_stem().and_then(|n| n.to_str()).map(String::from));
        }
    }
    names.sort();
    ensure!(!names.is_empty(), "{} holds nothing", web.display());
    let width = names.iter().map(String::len).max().unwrap_or(0);
    let mut out = format!("{:width$}  pixels %", "state");
    for rule in &RULES[1..] {
        write!(out, "  {rule:>5}")?;
    }
    out.push('\n');
    let mut details = String::new();
    let mut failed = 0;
    for name in &names {
        let (percent, faults) = one(&limits, web, app, name, only)
            .unwrap_or_else(|error| (None, vec![("files", format!("{error:#}"))]));
        let percent = percent.map_or("-".into(), |p| format!("{p:.2}"));
        write!(out, "{name:width$}  {percent:>8}")?;
        for rule in &RULES[1..] {
            let count = faults.iter().filter(|(of, _)| of == rule).count();
            let cell = match (only.contains(rule), count) {
                (false, _) => "-".into(),
                (true, 0) => "ok".into(),
                (true, n) => n.to_string(),
            };
            write!(out, "  {cell:>5}")?;
        }
        out.push_str(if faults.is_empty() { "\n" } else { "  FAIL\n" });
        failed += usize::from(!faults.is_empty());
        for (_, fault) in faults {
            writeln!(details, "{name}: {fault}")?;
        }
    }
    let rules = only.join(", ");
    writeln!(
        out,
        "{details}{failed} of {} differ; rules: {rules}",
        names.len()
    )?;
    Ok((out, failed == 0))
}

#[cfg(test)]
mod tests {
    use serde_json::{Value, json};
    use tempfile::TempDir;

    use super::*;

    const WIDTH: usize = 200;
    const HEIGHT: usize = 100;

    fn page() -> Value {
        json!({
            "scale": 1,
            "lines": [
                { "text": "Open", "x": 10, "y": 10, "w": 30, "h": 14 },
                { "text": "incident", "x": 44, "y": 10, "w": 50, "h": 14 },
                { "text": "web-1", "x": 150, "y": 10, "w": 40, "h": 14 },
            ],
            "boxes": [
                { "key": "move:ack", "x": 10, "y": 40, "w": 80, "h": 30 },
                { "key": "move:resolve", "x": 100, "y": 40, "w": 80, "h": 30 },
            ],
            "tree": [
                { "role": "generic", "name": "", "state": "" },
                { "role": "button", "name": "Acknowledge", "state": "" },
                { "role": "button", "name": "Resolve", "state": "disabled=true" },
            ],
            "tabs": ["move:ack", "move:resolve"],
        })
    }

    fn picture(card: u8) -> Picture {
        let rgb = (0..WIDTH * HEIGHT)
            .flat_map(|i| {
                let (x, y) = (i % WIDTH, i / WIDTH);
                [if y >= 80 && x < 100 { card } else { 20 }; 3]
            })
            .collect();
        Picture {
            width: WIDTH,
            height: HEIGHT,
            rgb,
        }
    }

    fn run(change: impl FnOnce(&mut Value), card: u8, only: &[&str]) -> (String, bool, TempDir) {
        let folder = tempfile::tempdir().unwrap();
        let [web, app] = ["web", "app"].map(|name| folder.path().join(name));
        let mut changed = page();
        change(&mut changed);
        for (to, page, card) in [(&web, page(), 60), (&app, changed, card)] {
            fs::create_dir(to).unwrap();
            fs::write(to.join("a.json"), page.to_string()).unwrap();
            picture(card).write(&to.join("a.png")).unwrap();
        }
        let (out, same) = compare(&web, &app, only).unwrap();
        (out, same, folder)
    }

    fn faults(change: impl FnOnce(&mut Value), card: u8) -> Vec<String> {
        let (out, same, _folder) = run(change, card, &RULES);
        let found: Vec<String> = out
            .lines()
            .filter_map(|line| line.strip_prefix("a: ").map(String::from))
            .collect();
        assert_eq!(same, found.is_empty(), "{out}");
        found
    }

    fn set(pointer: &'static str, value: Value) -> impl FnOnce(&mut Value) {
        move |page| *page.pointer_mut(pointer).unwrap() = value
    }

    #[test]
    fn the_same_pages_do_not_differ() {
        assert_eq!(faults(|_| {}, 60), Vec::<String>::new());
        assert_eq!(faults(|_| {}, 68), Vec::<String>::new());
    }

    #[test]
    fn a_moved_box_is_named() {
        assert_eq!(faults(set("/boxes/0/x", json!(12)), 60).len(), 0);
        assert_eq!(
            faults(set("/boxes/0/x", json!(13)), 60),
            ["box `move:ack` moved 3.0 px"]
        );
        assert_eq!(
            faults(set("/boxes/0/y", json!(37)), 60),
            ["box `move:ack` moved 3.0 px"]
        );
        assert_eq!(
            faults(set("/boxes/0/h", json!(27)), 60),
            ["box `move:ack` resized by 3.0 px"]
        );
    }

    #[test]
    fn a_changed_word_is_named() {
        assert_eq!(
            faults(set("/lines/2/text", json!("web-2")), 60),
            ["changed text: web “web-1”, app “web-2”"]
        );
        assert_eq!(
            faults(set("/lines/2/x", json!(153)), 60),
            ["text “web-1” starts +3.0, +0.0 px away"]
        );
        assert_eq!(
            faults(set("/lines/2/y", json!(13)), 60),
            ["text “web-1” starts +0.0, +3.0 px away"]
        );
        assert_eq!(faults(set("/lines/2/w", json!(41)), 60).len(), 0);
        assert_eq!(
            faults(set("/lines/2/w", json!(41.5)), 60),
            ["text “web-1” is 41.5 px wide, the web 40.0"]
        );
    }

    #[test]
    fn words_in_two_parts_are_one_line() {
        let one = json!([{ "text": "Open incident", "x": 10, "y": 10, "w": 84, "h": 14 },
            { "text": "web-1", "x": 150, "y": 10, "w": 40, "h": 14 }]);
        assert_eq!(faults(set("/lines", one), 60), Vec::<String>::new());
        assert_eq!(
            faults(set("/lines/1/x", json!(40)), 60),
            ["changed text: web “Open incident”, app “Openincident”",]
        );
        assert_eq!(
            faults(|page| drop(page["lines"].as_array_mut().unwrap().pop()), 60),
            ["missing text “web-1”"]
        );
    }

    #[test]
    fn a_missing_button_is_named() {
        let gone = |page: &mut Value| {
            page["boxes"].as_array_mut().unwrap().pop();
            page["tree"].as_array_mut().unwrap().pop();
        };
        assert_eq!(
            faults(gone, 60),
            [
                "missing control `move:resolve`",
                "screen reader misses button “Resolve” disabled=true"
            ]
        );
    }

    #[test]
    fn a_wrong_colour_is_named_and_drawn() {
        let (out, same, folder) = run(|_| {}, 69, &RULES);
        assert!(!same);
        assert!(
            out.contains("a: 11.12% of the pixels outside text differ"),
            "{out}"
        );
        assert_eq!(out.matches("a: ").count(), 1, "{out}");
        let side = Picture::read(&folder.path().join("app/failed/a.png")).unwrap();
        assert_eq!((side.width, side.height), (WIDTH * 3, HEIGHT));
        assert_eq!(
            side.rgb[(90 * side.width + 2 * WIDTH) * 3..][..3],
            [255, 0, 0]
        );
    }

    fn push(list: &'static str, value: Value) -> impl FnOnce(&mut Value) {
        move |page| page[list].as_array_mut().unwrap().push(value)
    }

    #[test]
    fn what_the_web_does_not_have_is_named() {
        let line = json!({ "text": "Soon", "x": 10, "y": 60, "w": 30, "h": 14 });
        assert_eq!(faults(push("lines", line), 60), ["extra text “Soon”"]);
        let control = json!({ "key": "ssh", "x": 10, "y": 60, "w": 30, "h": 14 });
        assert_eq!(faults(push("boxes", control), 60), ["extra control `ssh`"]);
        let node = json!({ "role": "link", "name": "Docs", "state": "" });
        assert_eq!(
            faults(push("tree", node), 60),
            ["screen reader also gets link “Docs” "]
        );
        let layout = json!({ "role": "generic", "name": "", "state": "" });
        assert_eq!(faults(push("tree", layout), 60), Vec::<String>::new());
        assert_eq!(
            faults(push("tabs", json!("ssh")), 60),
            ["tab order differs at stop 3: web `nothing`, app `ssh`"]
        );
    }

    #[test]
    fn a_narrower_line_is_named() {
        assert_eq!(
            faults(set("/lines/2/w", json!(38.5)), 60),
            ["text “web-1” is 38.5 px wide, the web 40.0"]
        );
    }

    #[test]
    fn lines_under_each_other_stay_apart() {
        let under = |y: u8| {
            move |page: &mut Value| {
                page["lines"] = json!([
                    { "text": "web-1", "x": 10, "y": 10, "w": 40, "h": 14 },
                    { "text": "database", "x": 10, "y": y, "w": 50, "h": 14 },
                ]);
            }
        };
        let folder = tempfile::tempdir().unwrap();
        let mut pages = [page(), page()];
        under(28)(&mut pages[0]);
        under(31)(&mut pages[1]);
        for (name, page) in ["web", "app"].into_iter().zip(pages) {
            fs::create_dir(folder.path().join(name)).unwrap();
            fs::write(folder.path().join(name).join("a.json"), page.to_string()).unwrap();
        }
        let [web, app] = ["web", "app"].map(|name| folder.path().join(name));
        let (out, _) = compare(&web, &app, &["text"]).unwrap();
        assert!(
            out.contains("a: text “database” starts +0.0, +3.0 px away\n1 of 1"),
            "{out}"
        );
    }

    #[test]
    fn colour_under_text_does_not_count_and_one_channel_does() {
        let folder = tempfile::tempdir().unwrap();
        let [web, app] = ["web", "app"].map(|name| folder.path().join(name));
        let paint = |to: &Path, area: Option<(usize, usize, usize, usize)>| {
            let mut made = picture(20);
            if let Some((left, top, width, height)) = area {
                for y in top..top + height {
                    for x in left..left + width {
                        made.rgb[(y * WIDTH + x) * 3 + 2] = 90;
                    }
                }
            }
            fs::create_dir_all(to).unwrap();
            fs::write(to.join("a.json"), page().to_string()).unwrap();
            made.write(&to.join("a.png")).unwrap();
        };
        paint(&web, None);
        paint(&app, Some((44, 10, 50, 14)));
        assert!(compare(&web, &app, &["pixels"]).unwrap().1);
        paint(&app, Some((0, 50, 100, 20)));
        assert!(!compare(&web, &app, &["pixels"]).unwrap().1);
    }

    #[test]
    fn what_cannot_be_compared_fails() {
        let (_, _, folder) = run(|_| {}, 60, &RULES);
        let [web, app] = ["web", "app"].map(|name| folder.path().join(name));
        for only in [&["colour"][..], &[]] {
            assert!(compare(&web, &app, only).is_err());
        }
        let small = Picture {
            width: 100,
            height: 100,
            rgb: vec![20; 30_000],
        };
        small.write(&app.join("a.png")).unwrap();
        let (out, same) = compare(&web, &app, &["pixels"]).unwrap();
        assert!(
            !same && out.contains("a: picture is 100×100, the web 200×100"),
            "{out}"
        );
        fs::remove_file(app.join("a.json")).unwrap();
        let (out, same) = compare(&web, &app, &["text"]).unwrap();
        assert!(!same && out.contains("FAIL"), "{out}");
        fs::remove_file(web.join("a.json")).unwrap();
        assert!(compare(&web, &app, &["text"]).is_err());
    }

    #[test]
    fn a_swapped_tab_order_is_named() {
        assert_eq!(
            faults(set("/tabs", json!(["move:resolve", "move:ack"])), 60),
            ["tab order differs at stop 1: web `move:ack`, app `move:resolve`"]
        );
    }

    #[test]
    fn the_screen_reader_keeps_the_order() {
        let swap = |page: &mut Value| page["tree"].as_array_mut().unwrap().swap(1, 2);
        assert_eq!(faults(swap, 60).len(), 1);
    }

    #[test]
    fn a_rule_without_its_data_fails() {
        let bare = |page: &mut Value| *page = json!({ "scale": 1 });
        assert_eq!(faults(bare, 60).len(), 4);
        let (_, same, _folder) = run(|page| *page = json!({ "scale": 1 }), 60, &["pixels"]);
        assert!(same);
    }

    #[test]
    fn a_rune_dump_gives_lines_and_boxes() {
        let dump = |page: &mut Value| {
            let lines = [("Open incident", 10, 84), ("web-1", 150, 40)];
            let mut elements: Vec<Value> = lines
                .map(|(text, x, w)| {
                    json!({ "rect": [x, 10, 100, 14], "text": text, "textSize": [w, 14] })
                })
                .to_vec();
            elements.push(json!({ "key": "move:ack", "rect": [10, 40, 80, 30] }));
            elements.push(json!({ "key": "move:resolve", "rect": [100, 40, 80, 30] }));
            page["elements"] = elements.into();
            page.as_object_mut().unwrap().remove("lines");
            page.as_object_mut().unwrap().remove("boxes");
        };
        assert_eq!(faults(dump, 60), Vec::<String>::new());
    }
}
