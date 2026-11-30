use std::{
    io::{self, Write},
    path::{Path, PathBuf},
};

use bytes::Bytes;
use falky_core::{
    ApiError,
    attachments::{AttachmentsApi, is_available},
    model::{AttachmentId, RoomId},
};
use iced::Task;

use super::{Chat, Message, Notice, Work};

pub(super) fn can_preview(content_type: &str) -> bool {
    matches!(
        content_type,
        "image/jpeg" | "image/png" | "image/webp" | "image/gif"
    )
}

impl Chat {
    pub(super) fn choose_save_location(&mut self, room: RoomId, id: AttachmentId) -> Task<Message> {
        let Some(file) = self
            .attachment(&room, &id)
            .filter(|file| is_available(file))
        else {
            return Task::none();
        };
        if self.saving.is_some() {
            return Task::none();
        }
        let name = suggested_name(&file.filename);
        self.saving = Some(id.clone());
        self.composers.entry(room.clone()).or_default().notice = None;
        self.work(async move {
            let destination = rfd::AsyncFileDialog::new()
                .set_file_name(name)
                .save_file()
                .await;
            Work::SaveLocation(room, id, destination.map(|handle| handle.path().to_owned()))
        })
    }

    pub(super) fn download_attachment(
        &mut self,
        room: RoomId,
        id: AttachmentId,
        path: Option<PathBuf>,
    ) -> Task<Message> {
        if self.saving.as_ref() != Some(&id) {
            return Task::none();
        }
        let Some(path) = path else {
            self.saving = None;
            return Task::none();
        };
        let limit = self.limits.output_bytes;
        let Some(file) = self
            .attachment(&room, &id)
            .filter(|file| is_available(file) && file.size <= limit as u64)
        else {
            return self.save_failed(room);
        };
        let bytes = file.size as usize;
        let api = AttachmentsApi(self.api.clone());
        self.work(async move {
            let result = api.download(&id, bytes).await;
            Work::Downloaded(room, id, path, result)
        })
    }

    pub(super) fn save_download(
        &mut self,
        room: RoomId,
        id: AttachmentId,
        path: PathBuf,
        result: Result<Bytes, ApiError>,
    ) -> Task<Message> {
        if self.saving.as_ref() != Some(&id) {
            return Task::none();
        }
        let Ok(bytes) = result else {
            return self.save_failed(room);
        };
        if !self
            .attachment(&room, &id)
            .is_some_and(|file| is_available(file) && file.size == bytes.len() as u64)
        {
            return self.save_failed(room);
        }
        self.work(async move {
            let saved = tokio::task::spawn_blocking(move || write_file(&path, &bytes)).await;
            Work::Saved(room, matches!(saved, Ok(Ok(()))))
        })
    }

    fn save_failed(&mut self, room: RoomId) -> Task<Message> {
        self.saving = None;
        self.composers.entry(room).or_default().notice = Some(Notice::SaveFailed);
        Task::none()
    }
}

fn suggested_name(name: &str) -> String {
    let leaf = name.rsplit(['/', '\\']).next().unwrap_or_default().trim();
    if leaf.is_empty() || leaf == "." || leaf == ".." {
        return "attachment".into();
    }
    leaf.replace(
        |ch: char| ch.is_control() || matches!(ch, ':' | '*' | '?' | '"' | '<' | '>' | '|'),
        "_",
    )
}

fn write_file(path: &Path, bytes: &[u8]) -> io::Result<()> {
    let directory = path.parent().ok_or(io::ErrorKind::InvalidInput)?;
    let mut temporary = tempfile::NamedTempFile::new_in(directory)?;
    temporary.write_all(bytes)?;
    temporary.persist(path)?;
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn saving_uses_the_chosen_destination_and_replaces_its_contents() {
        let dir = tempfile::tempdir().unwrap();
        let path = dir.path().join("chosen.txt");
        std::fs::write(&path, "previous").unwrap();
        write_file(&path, b"new").unwrap();
        assert_eq!(std::fs::read(&path).unwrap(), b"new");
        assert_eq!(dir.path().read_dir().unwrap().count(), 1);
        assert_eq!(suggested_name(r"../../dir\file.txt"), "file.txt");
        assert_eq!(suggested_name(".."), "attachment");
    }
}
