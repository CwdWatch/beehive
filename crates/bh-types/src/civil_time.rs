//! Proleptic Gregorian date arithmetic and UTC timestamp formatting shared across crates.

/// Days since 1970-01-01 for a proleptic Gregorian date (Howard Hinnant's `days_from_civil`).
///
/// Returns `None` for a year outside `-999_999_999..=999_999_999`. The month and day are not
/// validated; callers that need a real calendar date compare against [`civil_from_days`].
#[must_use]
pub fn days_from_civil(year: i64, month: u32, day: u32) -> Option<i64> {
    let month = i64::from(month);
    let day = i64::from(day);
    if !(-999_999_999..=999_999_999).contains(&year) {
        return None;
    }
    let y = if month <= 2 { year - 1 } else { year };
    let era = y.div_euclid(400);
    let yoe = y - era * 400;
    let mp = if month > 2 { month - 3 } else { month + 9 };
    let doy = (153 * mp + 2) / 5 + day - 1;
    let doe = yoe * 365 + yoe / 4 - yoe / 100 + doy;
    Some(era * 146_097 + doe - 719_468)
}

/// `(year, month, day)` for days since 1970-01-01 (Howard Hinnant's `civil_from_days`).
///
/// # Panics
///
/// Never for in-range input; the `expect`s guard conversions the algorithm bounds.
#[must_use]
pub fn civil_from_days(days: i64) -> (i64, u32, u32) {
    let z = days + 719_468;
    let era = z.div_euclid(146_097);
    let doe = z.rem_euclid(146_097);
    let yoe = (doe - doe / 1460 + doe / 36_524 - doe / 146_096) / 365;
    let y = yoe + era * 400;
    let doy = doe - (365 * yoe + yoe / 4 - yoe / 100);
    let mp = (5 * doy + 2) / 153;
    let day = doy - (153 * mp + 2) / 5 + 1;
    let month = if mp < 10 { mp + 3 } else { mp - 9 };
    let year = if month <= 2 { y + 1 } else { y };
    let month = u32::try_from(month).expect("month of a civil date is 1..=12");
    let day = u32::try_from(day).expect("day of a civil date is 1..=31");
    (year, month, day)
}

/// `(year, month, day, hour, minute, second)` in UTC for Unix seconds.
///
/// # Panics
///
/// Never for in-range input; the `expect`s guard conversions the algorithm bounds.
#[must_use]
pub fn civil_from_unix_secs(secs: i64) -> (i64, u32, u32, u32, u32, u32) {
    let (year, month, day) = civil_from_days(secs.div_euclid(86_400));
    let rem = secs.rem_euclid(86_400);
    let hour = u32::try_from(rem / 3600).expect("hour of a day is 0..=23");
    let minute = u32::try_from((rem % 3600) / 60).expect("minute is 0..=59");
    let second = u32::try_from(rem % 60).expect("second is 0..=59");
    (year, month, day, hour, minute, second)
}

/// `YYYY-MM-DDTHH:MM:SS.mmmZ` (like JavaScript's `toISOString`) for Unix milliseconds.
#[must_use]
pub fn iso_from_unix_ms(millis: i64) -> String {
    let (year, month, day, hour, minute, second) = civil_from_unix_secs(millis.div_euclid(1000));
    let ms = millis.rem_euclid(1000);
    format!("{year:04}-{month:02}-{day:02}T{hour:02}:{minute:02}:{second:02}.{ms:03}Z")
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn known_dates_round_trip() {
        assert_eq!(days_from_civil(1970, 1, 1), Some(0));
        assert_eq!(days_from_civil(2024, 2, 29), Some(19_782));
        assert_eq!(days_from_civil(2026, 12, 2), Some(20_789));
        assert_eq!(days_from_civil(1969, 12, 31), Some(-1));
        assert_eq!(civil_from_days(-1), (1969, 12, 31));
        assert_eq!(civil_from_days(19_782), (2024, 2, 29));
        assert_eq!(civil_from_days(20_789), (2026, 12, 2));
        assert_eq!(
            civil_from_unix_secs(1_700_000_000),
            (2023, 11, 14, 22, 13, 20)
        );
        assert_eq!(iso_from_unix_ms(0), "1970-01-01T00:00:00.000Z");
        assert_eq!(iso_from_unix_ms(-1), "1969-12-31T23:59:59.999Z");
    }
}
