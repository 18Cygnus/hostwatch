mod screens;

use rune::AppSpec;

fn main() {
    hw_kit::app(AppSpec {
        min_size: Some((641.0, 480.0)),
        ..AppSpec::new("hostwatch", (1280.0, 800.0), || (), screens::overview::view)
    })
    .run();
}
