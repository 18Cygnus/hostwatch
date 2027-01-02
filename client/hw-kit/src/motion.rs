use rune::{Curve, Easing};

pub const EASE: Easing = Easing::cubic(0.25, 0.1, 0.25, 1.0);
pub const EASE_OUT_SOFT: Easing = Easing::cubic(0.0, 0.0, 0.58, 1.0);
pub const EASE_OUT: Easing = Easing::cubic(0.23, 1.0, 0.32, 1.0);
pub const EASE_IN_OUT: Easing = Easing::cubic(0.77, 0.0, 0.175, 1.0);
pub const EASE_DRAWER: Easing = Easing::cubic(0.32, 0.72, 0.0, 1.0);

pub const HOVER: Curve = Curve::tween(0.15, EASE_OUT_SOFT);
pub const ROW: Curve = Curve::tween(0.12, EASE_OUT_SOFT);
pub const FIELD: Curve = Curve::tween(0.12, EASE);
pub const TRACK: Curve = Curve::tween(0.16, EASE);
pub const KNOB: Curve = Curve::tween(0.18, EASE_OUT);
pub const PILL: Curve = Curve::tween(0.22, EASE_IN_OUT);
pub const PILL_INK: Curve = Curve::tween(0.22, EASE);
pub const REVEAL: Curve = Curve::tween(0.2, EASE_OUT);
pub const TIP: Curve = Curve::tween(0.125, EASE_OUT);
