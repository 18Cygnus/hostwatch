use std::fs::File;

use rune::App;
use rune::tooling::{HeadlessStepper, HeadlessStepperConfig, RgbaFrame};

use crate::Gallery;

const SIZE: (f32, f32) = (1280.0, 4200.0);
const MARGIN: usize = 8;
const GAP: usize = 6;

const CONTROLS: &[&str] = &[
    "addhost",
    "signout",
    "delete",
    "retry",
    "back",
    "theme",
    "close",
    "range:1h",
    "range:24h",
    "itab:acked",
    "filter:0",
    "filter:1",
    "atoggle",
    "others",
    "ac-name",
    "email",
    "row:0",
    "row:1",
    "web-1",
    "edge-jk-1",
    "sort:cpu",
];

pub struct Picture {
    width: usize,
    height: usize,
    bytes: Vec<u8>,
}

impl From<RgbaFrame> for Picture {
    fn from(frame: RgbaFrame) -> Picture {
        Picture {
            width: frame.width as usize,
            height: frame.height as usize,
            bytes: frame.bytes,
        }
    }
}

impl Picture {
    fn new(width: usize, height: usize) -> Picture {
        let bytes = [128, 128, 128, 255].repeat(width * height);
        Picture {
            width,
            height,
            bytes,
        }
    }

    fn paste(&mut self, from: &Picture, left: usize, top: usize) {
        for row in 0..from.height {
            let source = row * from.width * 4;
            let target = ((top + row) * self.width + left) * 4;
            self.bytes[target..target + from.width * 4]
                .copy_from_slice(&from.bytes[source..source + from.width * 4]);
        }
    }

    pub fn save(&self, file: &str) {
        let file = File::create(file).unwrap();
        let mut encoder = png::Encoder::new(file, self.width as u32, self.height as u32);
        encoder.set_color(png::ColorType::Rgba);
        let mut writer = encoder.write_header().unwrap();
        writer.write_image_data(&self.bytes).unwrap();
    }
}

fn cut(frame: &RgbaFrame, [x, y, w, h]: [f32; 4]) -> Picture {
    let (left, top) = (x.round() as usize - MARGIN, y.round() as usize - MARGIN);
    let (width, height) = (
        (w.round() as usize).min(300) + 2 * MARGIN,
        h.round() as usize + 2 * MARGIN,
    );
    let mut bytes = Vec::new();
    for row in top..top + height {
        let row = frame.row(row as u32).unwrap();
        bytes.extend_from_slice(&row[left * 4..(left + width) * 4]);
    }
    Picture {
        width,
        height,
        bytes,
    }
}

pub fn draw(app: App<Gallery>, file: &str) {
    let config = HeadlessStepperConfig::default()
        .size(SIZE.0, SIZE.1)
        .scale(1.0);
    let mut window = HeadlessStepper::new(app, config).unwrap();
    window.step_frame().unwrap();
    let shoot = |window: &mut HeadlessStepper<Gallery>, rect| {
        window.step_frames(30).unwrap();
        cut(&window.read_rgba_buffer().unwrap(), rect)
    };
    let strips: Vec<Vec<Picture>> = CONTROLS
        .iter()
        .map(|key| {
            let rect = window
                .runtime()
                .presented(key)
                .unwrap_or_else(|| panic!("no {key}"))
                .0;
            let (x, y) = (
                rect[0] + (rect[2] / 2.0).min(140.0),
                rect[1] + rect[3] / 2.0,
            );
            let rest = shoot(&mut window, rect);
            window.runtime_mut().pointer_move(x, y);
            let hover = shoot(&mut window, rect);
            window.runtime_mut().pointer_down(x, y);
            let press = shoot(&mut window, rect);
            window.runtime_mut().pointer_leave();
            window.runtime_mut().pointer_up(-10.0, -10.0);
            window.update(|_, tx| tx.focus(*key, true));
            let focus = shoot(&mut window, rect);
            window.update(|_, tx| tx.blur());
            vec![rest, hover, press, focus]
        })
        .collect();
    let width = strips
        .iter()
        .map(|strip| strip.iter().map(|p| p.width + GAP).sum::<usize>())
        .max()
        .unwrap();
    let height = strips.iter().map(|strip| strip[0].height + GAP).sum();
    let mut sheet = Picture::new(width, height);
    let mut top = 0;
    for strip in &strips {
        let mut left = 0;
        for picture in strip {
            sheet.paste(picture, left, top);
            left += picture.width + GAP;
        }
        top += strip[0].height + GAP;
    }
    sheet.save(file);
}
