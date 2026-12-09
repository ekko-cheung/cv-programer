use cpui::{Bitmap, Ui};
use uuid::Uuid;

use crate::store::{Item, Store};

pub const DIALOG: &str = "clipboard-preview";

pub enum Content {
    Text(String),
    Image(Bitmap),
}

pub struct Preview {
    pub request: Uuid,
    id: i64,
    title: &'static str,
    detail: String,
    result: Option<Result<Content, String>>,
}

impl Preview {
    pub fn new(item: &Item) -> Self {
        let title = match item.category.as_str() {
            "code" => "Code preview",
            "file" => "File list preview",
            "image" => "Image preview",
            "link" => "Link preview",
            _ => "Clipboard preview",
        };
        Self {
            request: Uuid::new_v4(),
            id: item.id,
            title,
            detail: super::panel::exact_time(item.copied_at).unwrap_or_default(),
            result: None,
        }
    }

    pub fn complete(&mut self, request: Uuid, result: Result<Content, String>) {
        if request == self.request {
            self.result = Some(result);
        }
    }

    pub fn render(&mut self, ui: &mut Ui<'_>) -> Option<i64> {
        let mut close = false;
        let paste = ui.dialog(DIALOG).title(self.title).children(|ui| {
            if !self.detail.is_empty() {
                ui.text(&self.detail).muted();
            }
            match &mut self.result {
                None => {
                    ui.spinner();
                    ui.text("Loading preview…").muted();
                }
                Some(Err(error)) => {
                    ui.text(error).w_fill();
                }
                Some(Ok(Content::Text(text))) => {
                    ui.textarea(text)
                        .multiline(12)
                        .max_rows(12)
                        .w_fill()
                        .read_only()
                        .when(self.title == "Code preview", |input| input.mono())
                        .aria_label("Clipboard contents");
                }
                Some(Ok(Content::Image(image))) => {
                    let (width, height) = image.size();
                    ui.image(image)
                        .size(width as f32, height as f32)
                        .alt("Clipboard image");
                }
            }
            ui.row().w_fill().justify_end().gap(8).children(|ui| {
                close = ui.button("Close").clicked();
                ui.button("Paste item")
                    .primary()
                    .disabled(!matches!(self.result, Some(Ok(_))))
                    .clicked()
            })
        }) == Some(true);
        if close || paste {
            ui.close_dialog(DIALOG);
        }
        paste.then_some(self.id)
    }
}

pub fn load(store: &Store, id: i64) -> Result<Content, String> {
    let (kind, text, blob) = store
        .content(id)
        .map_err(|error| error.to_string())?
        .ok_or("This history item is no longer available.")?;
    if kind == "image" {
        return blob
            .as_deref()
            .and_then(|path| bitmap(path, 420, 280))
            .map(Content::Image)
            .ok_or_else(|| "Could not open the clipboard image.".into());
    }
    Ok(Content::Text(text))
}

pub fn bitmap(path: &str, width: u32, height: u32) -> Option<Bitmap> {
    let mut reader = image::ImageReader::open(path)
        .ok()?
        .with_guessed_format()
        .ok()?;
    let mut limits = image::Limits::default();
    limits.max_alloc = Some(160 * 1024 * 1024);
    reader.limits(limits);
    let rgba = reader.decode().ok()?.thumbnail(width, height).into_rgba8();
    let (width, height) = rgba.dimensions();
    Bitmap::from_rgba(width, height, rgba.into_raw())
}
