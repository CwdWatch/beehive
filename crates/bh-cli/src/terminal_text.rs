//! Terminal text helpers shared by the plain-text CLI reports.

/// Pad with spaces to a display width counted in chars (TS `padEnd`).
pub(crate) fn pad_end(text: &str, width: usize) -> String {
    let length = text.chars().count();
    if length >= width {
        text.to_string()
    } else {
        format!("{text}{}", " ".repeat(width - length))
    }
}

/// ANSI wrapper honoring chalk's enable rule (TTY + no `NO_COLOR`), with chalk's reset codes
/// (bold/dim close with 22, colors with 39).
pub(crate) fn paint(code: &str, text: &str) -> String {
    if use_color() {
        let reset = if code == "2" { "22" } else { "39" };
        format!("\x1b[{code}m{text}\x1b[{reset}m")
    } else {
        text.to_string()
    }
}

pub(crate) fn dim(text: &str) -> String {
    paint("2", text)
}

fn use_color() -> bool {
    std::env::var_os("NO_COLOR").is_none() && std::io::IsTerminal::is_terminal(&std::io::stdout())
}
