use rune::{El, LiveRegion, col, el, icon, row};
use rune_headless as headless;

use crate::controls::pressable;
use crate::icons;
use crate::motion::FIELD;
use crate::text::{self, control, say};
use crate::theme::Theme;

#[derive(Clone, Copy, Debug, Default, PartialEq, Eq, Hash)]
pub enum Copied {
    #[default]
    No,
    Yes,
    Failed,
}

#[must_use]
pub struct CopyBox<'a> {
    t: &'a Theme,
    key: String,
    code: String,
    copied: Copied,
}

pub fn copy_box(t: &Theme, key: impl Into<String>, code: impl Into<String>) -> CopyBox<'_> {
    CopyBox {
        t,
        key: key.into(),
        code: code.into(),
        copied: Copied::No,
    }
}

impl CopyBox<'_> {
    pub fn copied(mut self, copied: Copied) -> Self {
        self.copied = copied;
        self
    }

    pub fn on_copy<S: 'static>(self, told: impl Fn(&mut S, Copied) + Clone + 'static) -> El {
        let t = self.t;
        let (face, said) = match self.copied {
            Copied::No => (icon(&icons::COPY, 14.0).color(t.body), ""),
            Copied::Yes => (icon(&icons::CHECK, 14.0).color(t.body), "Copied"),
            Copied::Failed => {
                let words = if cfg!(target_os = "macos") {
                    "Press ⌘C"
                } else {
                    "Press Ctrl+C"
                };
                (say(words, control(text::META), t.body).nowrap(), words)
            }
        };
        let words = self.code.clone();
        let button = pressable(row(), t.panel, t.press)
            .key(self.key.clone())
            .center()
            .min_w(28.0)
            .h(28.0)
            .px(7.0)
            .radius(6.0)
            .border(1.0, t.line_2)
            .child(face.group_color(t.text));
        let button = headless::Button::new(button)
            .label("Copy")
            .on_press(move |_: &mut S, tx: &mut rune::Tx| {
                let told = told.clone();
                tx.copy_then(words.clone(), move |s: &mut S, done, _| {
                    told(
                        s,
                        if done.is_ok() {
                            Copied::Yes
                        } else {
                            Copied::Failed
                        },
                    );
                });
            })
            .build();
        let corner = row()
            .pin(None, Some(6.0), Some(6.0), None)
            .child(button)
            .child(announcement(said));
        let corner = if self.copied == Copied::No {
            corner
                .group_opacity(0.0, 1.0)
                .group_focus_within(self.key)
                .group_motion(FIELD, FIELD)
        } else {
            corner
        };
        col()
            .w_full()
            .hover_group_pointer()
            .child(
                row()
                    .w_full()
                    .py(11.0)
                    .pl(13.0)
                    .pr(40.0)
                    .radius(10.0)
                    .fill(t.bg)
                    .border(1.0, t.line_2)
                    .child(
                        say(&*self.code, text::CODE, t.text)
                            .no_wrap_ranges(words_of(&self.code))
                            .selectable(true)
                            .w_full()
                            .wrap_anywhere(),
                    ),
            )
            .child(corner)
    }
}

fn words_of(code: &str) -> Vec<std::ops::Range<usize>> {
    let start = code.as_ptr() as usize;
    code.split_whitespace()
        .map(|word| {
            let from = word.as_ptr() as usize - start;
            from..from + word.len()
        })
        .collect()
}

fn announcement(said: &'static str) -> El {
    el().size(0.0, 0.0)
        .role("status")
        .label(said)
        .live_region(LiveRegion::Polite)
}
