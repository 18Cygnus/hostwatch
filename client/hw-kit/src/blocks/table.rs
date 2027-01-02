use std::borrow::Cow;
use std::ops::Range;
use std::rc::Rc;

use rune::{Color, El, Shape, canvas_with, col, el, icon, row};
use rune_headless as headless;
use rune_headless::table::{
    SortDir, TableRole, aria_cell, aria_column_header, aria_row, aria_row_header, aria_table,
};

use crate::controls::pressable;
use crate::icons::{self, CRIT};
use crate::motion::{HOVER, ROW};
use crate::text::{self, caps, mono, quiet, say};
use crate::theme::{Theme, ring};

const ROW_HEIGHT: f32 = 38.0;

#[derive(Clone, Copy)]
enum Width {
    Fixed(f32),
    Share(f32),
}

#[derive(Clone, Copy)]
pub struct Column {
    key: &'static str,
    label: &'static str,
    end: bool,
    width: Width,
    sortable: bool,
}

impl Column {
    pub const fn new(key: &'static str, label: &'static str) -> Column {
        Column {
            key,
            label,
            end: false,
            width: Width::Share(1.0),
            sortable: true,
        }
    }

    pub const fn end(self) -> Column {
        Column { end: true, ..self }
    }

    pub const fn wide(self, points: f32) -> Column {
        Column {
            width: Width::Fixed(points),
            ..self
        }
    }

    pub const fn share(self, share: f32) -> Column {
        Column {
            width: Width::Share(share),
            ..self
        }
    }

    pub const fn plain(self) -> Column {
        Column {
            sortable: false,
            ..self
        }
    }

    fn cell(self) -> El {
        let cell = row().items_center().min_w(0.0);
        let cell = match self.width {
            Width::Fixed(points) => cell.w(points),
            Width::Share(share) => cell.grow(share).flex_basis(0.0).shrink(),
        };
        if self.end { cell.justify_end() } else { cell }
    }
}

pub struct Row {
    pub name: String,
    pub cells: Vec<El>,
    pub silent: Option<Silent>,
}

pub struct Silent {
    pub columns: Range<usize>,
    pub words: String,
    pub detail: &'static str,
    pub time: String,
}

#[must_use]
pub struct Table<'a> {
    t: &'a Theme,
    label: &'static str,
    act: &'static str,
    columns: &'static [Column],
    sorted: Option<(&'static str, SortDir)>,
}

pub fn table<'a>(
    t: &'a Theme,
    label: &'static str,
    act: &'static str,
    columns: &'static [Column],
) -> Table<'a> {
    Table {
        t,
        label,
        act,
        columns,
        sorted: None,
    }
}

impl Table<'_> {
    pub fn sorted(mut self, column: &'static str, way: SortDir) -> Self {
        self.sorted = Some((column, way));
        self
    }

    pub fn rows<S: 'static>(
        self,
        count: usize,
        key: impl for<'s> Fn(&'s S, usize) -> Cow<'s, str> + 'static,
        draw: impl Fn(&S, &Theme, usize) -> Row + 'static,
        sort: impl Fn(&mut S, &'static str) + 'static,
        open: impl Fn(&mut S, usize) + 'static,
    ) -> El {
        let Table { t, columns, .. } = self;
        let sort = Rc::new(sort);
        let heads = columns.iter().enumerate().map(|(at, column)| {
            let sort = sort.clone();
            self.head(at, *column, move |s: &mut S| sort(s, column.key))
        });
        let head = aria_row(row().w_full(), None, Some(1), None).children(heads);
        let open = Rc::new(open);
        let t = *t;
        let body = col().w_full().role("rowgroup").virtual_rows(
            count,
            ROW_HEIGHT,
            key,
            move |s: &S, at| {
                let open = open.clone();
                data_row(&t, columns, at, draw(s, &t, at)).on_press(move |s: &mut S| open(s, at))
            },
        );
        aria_table(
            col().w_full(),
            TableRole::Table,
            Some(self.label),
            Some(count + 1),
            Some(columns.len()),
        )
        .child(head)
        .child(body)
    }

    fn head<S: 'static>(&self, at: usize, column: Column, sort: impl Fn(&mut S) + 'static) -> El {
        let t = self.t;
        let way = self
            .sorted
            .and_then(|(key, way)| (key == column.key).then_some(way));
        let ink = if way.is_some() { t.accent } else { t.faint };
        let arrow = way.map(|way| {
            let drawing = match way {
                SortDir::Ascending => &icons::CARET_UP,
                SortDir::Descending => &icons::CARET,
            };
            icon(drawing, 10.0).color(ink)
        });
        let face = row()
            .w_full()
            .items_center()
            .gap(4.0)
            .pt(12.0)
            .px(12.0)
            .pb(10.0)
            .child(caps(column.label, text::CAPS, ink).nowrap())
            .children(arrow);
        let face = if column.end { face.justify_end() } else { face };
        let face = if column.sortable {
            let face = pressable(face, Color::TRANSPARENT, t.press)
                .key(format!("{}:{}", self.act, column.key));
            headless::Button::new(if way.is_some() {
                face
            } else {
                face.press_color(t.body)
            })
            .label(column.label)
            .on_press(sort)
            .build()
        } else {
            face
        };
        aria_column_header(column.cell(), column.label, way, Some(at + 1)).child(face)
    }
}

fn data_row(t: &Theme, columns: &[Column], at: usize, content: Row) -> El {
    let Row {
        name,
        cells,
        mut silent,
    } = content;
    let covered = silent
        .as_ref()
        .map_or(0..0, |silent| silent.columns.clone());
    let last = columns.len() - 1;
    let cells = cells.into_iter().zip(columns).enumerate();
    let cells = cells.filter_map(|(at, (content, column))| {
        if at == covered.start && !covered.is_empty() {
            let span = span(&columns[covered.clone()])
                .h_full()
                .center()
                .child(hatch(t))
                .child(down_pill(t, silent.take()?));
            return Some(aria_cell(span, false, Some(at + 1), Some(covered.len())));
        }
        if covered.contains(&at) {
            return None;
        }
        let cell = column.cell().h_full().px(12.0).child(content);
        let cell = if at == last {
            cell.child(chevron(t))
        } else {
            cell
        };
        Some(if at == 0 {
            aria_row_header(cell, "", Some(1))
        } else {
            aria_cell(cell, false, Some(at + 1), None)
        })
    });
    let cells: Vec<El> = cells.collect();
    let body = pressable(row(), Color::TRANSPARENT, t.press)
        .w_full()
        .h(ROW_HEIGHT)
        .hover(t.hover)
        .hover_motion(ROW, ROW)
        .hover_group_pointer()
        .press_group()
        .focusable(true)
        .press_on_return()
        .focus_ring(2.0, -2.0, t.accent)
        .border_sides([1.0, 0.0, 0.0, 0.0], t.line)
        .border_layout()
        .children(cells);
    aria_row(body, None, Some(at + 2), None).label(name)
}

fn span(columns: &[Column]) -> El {
    let (shares, points) = columns
        .iter()
        .fold((0.0, 0.0), |(shares, points), column| match column.width {
            Width::Share(share) => (shares + share, points),
            Width::Fixed(width) => (shares, points + width),
        });
    row().grow(shares).flex_basis(points).min_w(0.0)
}

fn chevron(t: &Theme) -> El {
    icon(&icons::CHEV, 16.0)
        .color(t.accent)
        .pin(None, Some(11.0), Some(9.0), None)
        .group_opacity(0.0, 1.0)
        .group_motion(HOVER, HOVER)
}

fn down_pill(t: &Theme, silent: Silent) -> El {
    let Silent {
        words,
        detail,
        time,
        ..
    } = silent;
    let detail = (!detail.is_empty()).then(|| {
        row()
            .items_center()
            .gap(8.0)
            .child(el().size(1.0, 12.0).fill(t.crit_edge))
            .child(
                row()
                    .items_baseline()
                    .child(quiet(t, format!("{detail} "), text::SMALL, t.muted).nowrap())
                    .child(say(time, mono(text::META), t.body).nowrap()),
            )
    });
    row()
        .items_center()
        .gap(8.0)
        .h(24.0)
        .pl(9.0)
        .pr(11.0)
        .radius(12.0)
        .fill(t.pill_bg)
        .border(1.0, t.crit_edge)
        .box_shadow(ring(4.0, t.bg))
        .child(icon(&CRIT, 13.0).color(t.crit))
        .child(say(words, text::flowing(text::SMALL_MEDIUM), t.crit_ink).nowrap())
        .children(detail)
}

fn hatch(t: &Theme) -> El {
    let ink = t.hatch;
    el().absolute(0.0, 0.0)
        .w_full()
        .h_full()
        .clip_soft(0.0)
        .child(
            canvas_with(move |[width, height], _| {
                let step = 6.0 * std::f32::consts::SQRT_2;
                let stripes = ((width + height) / (2.0 * step)).ceil() as usize;
                (0..stripes).fold(Shape::new(), |shape, n| {
                    let from = n as f32 * 2.0 * step;
                    let to = from + step;
                    let (low, high) = (from - height, to - height);
                    shape.fill_svg(
                        &format!("M{from} 0L{to} 0L{high} {height}L{low} {height}Z"),
                        ink,
                    )
                })
            })
            .w_full()
            .h_full(),
        )
}
