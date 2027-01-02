use hw_kit::{Mode, Scheme, Theme};
use rune::{Cx, El};

pub fn view(_: &(), cx: &mut Cx<()>) -> El {
    hw_kit::page(&Theme::new(Scheme::Hostwatch, Mode::Dark), cx)
}
