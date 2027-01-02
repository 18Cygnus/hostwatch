use rune::{CaretStyle, El, TextEdit, el};
use rune_headless::TextField;

use super::DIMMED;
use crate::motion::FIELD;
use crate::text::{self, control, mono};
use crate::theme::Theme;

#[must_use]
pub struct Field<'a> {
    t: &'a Theme,
    edit: &'a TextEdit,
    label: String,
    key: Option<String>,
    placeholder: String,
    mono: bool,
    secret: bool,
    invalid: bool,
    disabled: bool,
}

pub fn field<'a>(t: &'a Theme, label: impl Into<String>, edit: &'a TextEdit) -> Field<'a> {
    Field {
        t,
        edit,
        label: label.into(),
        key: None,
        placeholder: String::new(),
        mono: false,
        secret: false,
        invalid: false,
        disabled: false,
    }
}

pub fn password<'a>(t: &'a Theme, label: impl Into<String>, edit: &'a TextEdit) -> Field<'a> {
    Field {
        secret: true,
        ..field(t, label, edit)
    }
}

impl Field<'_> {
    pub fn key(mut self, key: impl Into<String>) -> Self {
        self.key = Some(key.into());
        self
    }

    pub fn placeholder(mut self, hint: impl Into<String>) -> Self {
        self.placeholder = hint.into();
        self
    }

    pub fn mono(mut self) -> Self {
        self.mono = true;
        self
    }

    pub fn invalid(mut self, invalid: bool) -> Self {
        self.invalid = invalid;
        self
    }

    pub fn disabled(mut self, disabled: bool) -> Self {
        self.disabled = disabled;
        self
    }

    pub fn on_edit<S: 'static>(
        self,
        lens: impl for<'a> Fn(&'a mut S) -> &'a mut TextEdit + 'static,
    ) -> El {
        let t = self.t;
        let font = control(if self.mono {
            mono(text::BODY)
        } else {
            text::BODY
        });
        let mut caret = CaretStyle::default();
        caret.width = 1.0;
        let input = rune::text_input(self.edit, font)
            .color(t.text)
            .placeholder(&*self.placeholder, t.faint)
            .caret_style(caret)
            .w_full()
            .no_focus_ring();
        let mut input = TextField::wrap(input)
            .single_line()
            .label(self.label)
            .secure(self.secret)
            .invalid(self.invalid)
            .disabled(self.disabled)
            .on_edit(lens);
        if let Some(key) = self.key {
            input = input.key(key);
        }
        let edge = if self.invalid { t.crit } else { t.line_2 };
        let frame = rune::row()
            .items_center()
            .w_full()
            .h(36.0)
            .px(11.0)
            .radius(9.0)
            .fill(t.bg)
            .border(1.0, edge)
            .child(input.build());
        if self.disabled {
            return frame.layer_opacity(DIMMED);
        }
        let frame = if self.invalid {
            frame
        } else {
            frame.hover_border(t.faint).hover_motion(FIELD, FIELD)
        };
        el().w_full()
            .radius(9.0)
            .focus_within_ring(3.0, 0.0, t.accent.alpha(0.18))
            .child(
                TextField::textbox_container(frame)
                    .focus_within_ring(1.0, -1.0, t.accent)
                    .focus_ring_radius(9.0),
            )
    }
}
