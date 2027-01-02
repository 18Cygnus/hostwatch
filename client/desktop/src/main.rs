mod device;
mod kit;
#[expect(dead_code)]
mod screens;

use rune::AppSpec;

fn main() {
    device::run(AppSpec {
        min_size: Some((641.0, 480.0)),
        ..AppSpec::new(
            "hostwatch",
            (1280.0, 800.0),
            || unreachable!(),
            device::view,
        )
    });
}
