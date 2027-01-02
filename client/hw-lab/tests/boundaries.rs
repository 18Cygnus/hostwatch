use std::process::Command;

const RUNE: &str = "https://github.com/anomalyco/rune";

fn packages(of: &str) -> String {
    let tree = Command::new(env!("CARGO"))
        .args([
            "tree",
            "--locked",
            "--target",
            "all",
            "--edges",
            "normal,build",
        ])
        .args(["--prefix", "none", "--package", of])
        .output()
        .unwrap();
    assert!(
        tree.status.success(),
        "{}",
        String::from_utf8_lossy(&tree.stderr)
    );
    String::from_utf8(tree.stdout).unwrap()
}

#[test]
fn only_the_desktop_and_its_kit_know_rune_and_they_ship_without_the_lab() {
    let desktop = packages("desktop");
    assert!(desktop.contains(RUNE), "{desktop}");
    assert!(!desktop.contains("hw-lab v"), "{desktop}");
    let kit = packages("hw-kit");
    assert!(kit.contains(RUNE), "{kit}");
    for ours in ["hw-state v", "hw-core v", "hw-lab v", "desktop v"] {
        assert!(!kit.contains(ours), "hw-kit uses {ours}:\n{kit}");
    }
    for other in ["hw-state", "hw-core", "hw-lab"] {
        let tree = packages(other);
        assert!(tree.starts_with(other), "{tree}");
        assert!(!tree.contains(RUNE), "{other} uses Rune:\n{tree}");
    }
}
