mod kit;
mod screens;

use rune::AppSpec;

fn main() {
    rune::run(AppSpec {
        min_size: Some((641.0, 480.0)),
        ..AppSpec::new("hostwatch", (1280.0, 800.0), || (), screens::overview::view)
    });
}
