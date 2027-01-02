pub fn incident(url: &str) -> Option<&str> {
    let id = url.strip_prefix("hostwatch://incident/")?;
    let ulid = id.strip_prefix("inc_")?;
    let crockford = |c: u8| c.is_ascii_digit() || (c.is_ascii_uppercase() && !b"ILOU".contains(&c));
    (ulid.len() == 26 && ulid.bytes().all(crockford)).then_some(id)
}
