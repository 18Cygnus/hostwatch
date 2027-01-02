use std::{env, fs::File, io::BufReader, path::Path, process::Command};

#[test]
fn an_empty_window_is_drawn_to_a_png_without_a_screen() {
    let path = Path::new(env!("CARGO_TARGET_TMPDIR")).join("window.png");
    let drawn = Command::new(env!("CARGO_BIN_EXE_desktop"))
        .arg("--snap")
        .arg(&path)
        .args(["--scale", "1"])
        .env_remove("DISPLAY")
        .env_remove("WAYLAND_DISPLAY")
        .status()
        .unwrap();
    assert!(drawn.success());
    let file = BufReader::new(File::open(path).unwrap());
    let mut reader = png::Decoder::new(file).read_info().unwrap();
    let mut pixels = vec![0; reader.output_buffer_size().unwrap()];
    let frame = reader.next_frame(&mut pixels).unwrap();
    assert_eq!((frame.width, frame.height), (1280, 800));
    assert_eq!(frame.color_type, png::ColorType::Rgba);
    assert!(pixels.chunks(4).all(|pixel| pixel == [11, 13, 16, 255]));
}
