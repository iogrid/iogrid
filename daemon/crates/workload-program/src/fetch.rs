//! Fetches the image of a customer's program. Every place needs that, and in each it goes the same way: past
//! the guard of this home, within limits, and each part by its digest.

pub(crate) mod coming;
pub(crate) mod image;
pub(crate) mod registry;

use crate::place::Trouble;

pub(crate) fn here(e: impl std::fmt::Display) -> Trouble {
    Trouble::Here(e.to_string())
}
