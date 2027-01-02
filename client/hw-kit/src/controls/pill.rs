use rune::{Color, El, TextStyle, el, row};
use rune_headless::Toggle;

use super::button::{pressable, veil};
use crate::motion::{PILL, PILL_INK};
use crate::text::{self, num, say};
use crate::theme::Theme;

pub struct Choice {
    arg: String,
    label: String,
    count: Option<usize>,
}

impl Choice {
    pub fn new(arg: impl Into<String>, label: impl Into<String>) -> Choice {
        Choice {
            arg: arg.into(),
            label: label.into(),
            count: None,
        }
    }

    pub fn count(mut self, count: usize) -> Choice {
        self.count = Some(count);
        self
    }
}

impl From<&str> for Choice {
    fn from(label: &str) -> Choice {
        Choice::new(label, label)
    }
}

#[must_use]
pub struct Pill<'a> {
    t: &'a Theme,
    act: &'static str,
    label: Option<String>,
    choices: Vec<Choice>,
    chosen: usize,
    look: Look,
}

#[derive(Clone, Copy)]
struct Look {
    height: f32,
    inset: f32,
    gap: f32,
    radius: f32,
    padding: f32,
    count_gap: f32,
    grow: bool,
}

pub fn pill<'a, C: Into<Choice>>(
    t: &'a Theme,
    act: &'static str,
    choices: impl IntoIterator<Item = C>,
    chosen: usize,
) -> Pill<'a> {
    Pill {
        t,
        act,
        label: None,
        choices: choices.into_iter().map(Into::into).collect(),
        chosen,
        look: Look {
            height: 28.0,
            inset: 3.0,
            gap: 0.0,
            radius: 10.0,
            padding: 12.0,
            count_gap: 7.0,
            grow: false,
        },
    }
}

pub fn tabs<'a, C: Into<Choice>>(
    t: &'a Theme,
    act: &'static str,
    choices: impl IntoIterator<Item = C>,
    chosen: usize,
) -> Pill<'a> {
    Pill {
        look: Look {
            height: 32.0,
            inset: 4.0,
            gap: 4.0,
            radius: 11.0,
            padding: 12.0,
            count_gap: 7.0,
            grow: true,
        },
        ..pill(t, act, choices, chosen)
    }
}

const LABEL: TextStyle = text::CONTROL_MEDIUM;
const COUNT: TextStyle = num(text::META_MEDIUM);

impl Pill<'_> {
    pub fn snug(mut self) -> Self {
        self.look.padding = 2.0;
        self.look.count_gap = 5.0;
        self
    }

    pub fn label(mut self, label: impl Into<String>) -> Self {
        self.label = Some(label.into());
        self
    }

    pub fn on_pick<S: 'static>(self, pick: impl Fn(&mut S, usize) + Clone + 'static) -> El {
        let Pill { t, act, look, .. } = self;
        let options = self.choices.into_iter().enumerate().map(|(at, choice)| {
            let chosen = at == self.chosen;
            let ink = if chosen { t.text } else { t.muted };
            let mut face = row()
                .center()
                .gap(look.count_gap)
                .h(look.height)
                .px(look.padding)
                .child(
                    say(&*choice.label, LABEL, ink)
                        .nowrap()
                        .text_color_motion(PILL_INK),
                );
            if let Some(count) = choice.count {
                face = face.child(say(count.to_string(), COUNT, t.faint));
            }
            let wide = |words: &str, font| rune::text::measure(words, &[], font, None).0;
            let counted = choice
                .count
                .map_or(0.0, |n| look.count_gap + wide(&n.to_string(), COUNT));
            let content = wide(&choice.label, LABEL) + counted + 2.0 * look.padding;
            let name = match choice.count {
                Some(count) => format!("{} {count}", choice.label),
                None => choice.label,
            };
            let pick = pick.clone();
            let body = row()
                .justify_center()
                .radius(7.0)
                .key(format!("{act}:{}", choice.arg));
            let body = if chosen {
                body.paint_order(-1)
                    .press_group()
                    .child(thumb(t, act))
                    .child(veil(7.0, t.press))
            } else {
                pressable(body, Color::TRANSPARENT, t.press).press_color(t.body)
            };
            let body = body.child(face);
            let option = Toggle::new(chosen, body)
                .label(name)
                .on_toggle_tx(move |s: &mut S, tx| {
                    if tx.press_point().is_none() {
                        tx.instant();
                    }
                    pick(s, at);
                })
                .build();
            if look.grow {
                option.grow(1.0).flex_basis(content)
            } else {
                option
            }
        });
        let mut group = row()
            .role("group")
            .padding(look.inset)
            .gap(look.gap)
            .radius(look.radius)
            .fill(t.raise)
            .children(options);
        if let Some(label) = self.label {
            group = group.label(label);
        }
        group
    }
}

fn thumb(t: &Theme, act: &str) -> El {
    let id = format!("{act}-pill");
    el().key(&*id)
        .absolute(0.0, 0.0)
        .w_full()
        .h_full()
        .radius(7.0)
        .fill(t.panel)
        .border(1.0, t.line_2)
        .matched(id)
        .matched_in_place()
        .matched_motion(PILL)
        .transition(rune::Transition::none())
        .a11y_hidden()
}
