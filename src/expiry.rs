use std::{
    sync::{Arc, atomic::Ordering},
    thread,
    time::Duration,
};

use crate::{
    AppState,
    app::{Event, Events},
    store::now_ms,
};

pub fn spawn(state: Arc<AppState>, events: Events) {
    thread::spawn(move || {
        loop {
            let expired = {
                let _images = state.images.lock().unwrap();
                state.store.delete_expired(now_ms())
            };
            match expired {
                Ok(count) if count > 0 => {
                    state.sync_dirty.store(true, Ordering::Relaxed);
                    events.send(Event::HistoryChanged);
                }
                Err(error) => eprintln!("Could not expire sensitive clips: {error}"),
                _ => {}
            }

            let delay = state
                .store
                .next_expiry_at()
                .ok()
                .flatten()
                .map(|expires| expires.saturating_sub(now_ms()).clamp(100, 5_000) as u64)
                .unwrap_or(5_000);
            thread::sleep(Duration::from_millis(delay));
        }
    });
}
