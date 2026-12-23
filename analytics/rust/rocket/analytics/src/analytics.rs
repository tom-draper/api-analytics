use chrono::Utc;
use reqwest::Client;
use rocket::fairing::{Fairing, Info, Kind};
use rocket::http::Status;
use rocket::request::{FromRequest, Outcome};
use rocket::{Data, Request, Response};
use serde::Serialize;
use std::sync::{Arc, Mutex, OnceLock};
use std::time::{Duration, Instant};
use tokio::time::interval;

#[derive(Debug, Clone, Serialize)]
struct RequestData {
    hostname: String,
    ip_address: Option<String>,
    path: String,
    user_agent: String,
    method: String,
    response_time: u32,
    status: u16,
    user_id: Option<String>,
    created_at: String,
}

type StringMapper = dyn for<'a> Fn(&Request<'a>) -> String + Send + Sync;

struct Config {
    privacy_level: i32,
    server_url: String,
    get_hostname: Box<StringMapper>,
    get_ip_address: Box<StringMapper>,
    get_path: Box<StringMapper>,
    get_user_agent: Box<StringMapper>,
    get_user_id: Box<StringMapper>,
}

impl Default for Config {
    fn default() -> Self {
        Self {
            privacy_level: 0,
            server_url: String::from("https://www.apianalytics-server.com/"),
            get_hostname: Box::new(get_hostname),
            get_ip_address: Box::new(get_ip_address),
            get_path: Box::new(get_path),
            get_user_agent: Box::new(get_user_agent),
            get_user_id: Box::new(get_user_id),
        }
    }
}

fn get_hostname(req: &Request) -> String {
    req.host()
        .map(|h| h.to_string())
        .unwrap_or_default()
}

fn get_ip_address(req: &Request) -> String {
    if let Some(val) = req
        .headers()
        .get_one("cf-connecting-ip")
        .map(|s| s.trim().to_owned())
        .filter(|s| !s.is_empty())
    {
        return val;
    }

    if let Some(val) = req
        .headers()
        .get_one("x-forwarded-for")
        .and_then(|s| s.split(',').next())
        .map(|s| s.trim().to_owned())
        .filter(|s| !s.is_empty())
    {
        return val;
    }

    if let Some(val) = req
        .headers()
        .get_one("x-real-ip")
        .map(|s| s.trim().to_owned())
        .filter(|s| !s.is_empty())
    {
        return val;
    }

    req.client_ip()
        .map(|ip| ip.to_string())
        .unwrap_or_default()
}

fn get_path(req: &Request) -> String {
    req.uri().path().to_string()
}

fn get_user_agent(req: &Request) -> String {
    req.headers()
        .get_one("User-Agent")
        .unwrap_or_default()
        .to_owned()
}

fn get_user_id(_req: &Request) -> String {
    String::new()
}

pub struct Analytics {
    api_key: String,
    config: Config,
    uploader: OnceLock<Arc<Uploader>>,
}

impl Analytics {
    pub fn new(api_key: String) -> Self {
        Self {
            api_key,
            config: Config::default(),
            uploader: OnceLock::new(),
        }
    }

    // Created on first use, after any `with_*` builder call has run.
    fn uploader(&self) -> &Arc<Uploader> {
        self.uploader.get_or_init(|| {
            Arc::new(Uploader::new(
                self.api_key.clone(),
                self.config.server_url.clone(),
                self.config.privacy_level,
            ))
        })
    }

    pub fn with_privacy_level(mut self, privacy_level: i32) -> Self {
        self.config.privacy_level = privacy_level;
        self
    }

    pub fn with_server_url(mut self, server_url: String) -> Self {
        self.config.server_url = if server_url.ends_with('/') {
            server_url
        } else {
            server_url + "/"
        };
        self
    }

    pub fn with_hostname_mapper<F>(mut self, mapper: F) -> Self
    where
        F: for<'a> Fn(&Request<'a>) -> String + Send + Sync + 'static,
    {
        self.config.get_hostname = Box::new(mapper);
        self
    }

    pub fn with_ip_address_mapper<F>(mut self, mapper: F) -> Self
    where
        F: for<'a> Fn(&Request<'a>) -> String + Send + Sync + 'static,
    {
        self.config.get_ip_address = Box::new(mapper);
        self
    }

    pub fn with_path_mapper<F>(mut self, mapper: F) -> Self
    where
        F: for<'a> Fn(&Request<'a>) -> String + Send + Sync + 'static,
    {
        self.config.get_path = Box::new(mapper);
        self
    }

    pub fn with_user_agent_mapper<F>(mut self, mapper: F) -> Self
    where
        F: for<'a> Fn(&Request<'a>) -> String + Send + Sync + 'static,
    {
        self.config.get_user_agent = Box::new(mapper);
        self
    }

    pub fn with_user_id_mapper<F>(mut self, mapper: F) -> Self
    where
        F: for<'a> Fn(&Request<'a>) -> String + Send + Sync + 'static,
    {
        self.config.get_user_id = Box::new(mapper);
        self
    }
}

#[derive(Clone)]
pub struct Start<T = Instant>(T);

// The logger ignores requests past the 2000th in an upload.
const MAX_BATCH_SIZE: usize = 2000;
// The most requests held while the logger is unreachable.
const MAX_BUFFERED: usize = 10_000;
const FLUSH_INTERVAL: Duration = Duration::from_secs(60);

#[derive(Debug, Serialize)]
struct Payload<'a> {
    api_key: &'a str,
    requests: &'a [RequestData],
    framework: &'static str,
    privacy_level: i32,
}

fn new_client() -> Client {
    Client::builder()
        .timeout(Duration::from_secs(10))
        .build()
        .unwrap_or_else(|_| Client::new())
}

struct Uploader {
    api_key: String,
    server_url: String,
    privacy_level: i32,
    client: Client,
    requests: Mutex<Vec<RequestData>>,
}

impl Uploader {
    fn new(api_key: String, server_url: String, privacy_level: i32) -> Self {
        Self {
            api_key,
            server_url,
            privacy_level,
            client: new_client(),
            requests: Mutex::new(Vec::new()),
        }
    }

    fn push(&self, request: RequestData) {
        let mut requests = self.requests.lock().unwrap();
        if requests.len() < MAX_BUFFERED {
            requests.push(request);
        }
    }

    // Uploads everything buffered so far in batches the logger accepts in full.
    // Stops at the first temporary failure, as the batches after it would most
    // likely fail too, and puts the unsent requests back to retry later.
    async fn flush(&self, client: &Client) {
        let mut pending = std::mem::take(&mut *self.requests.lock().unwrap());
        while !pending.is_empty() {
            let count = pending.len().min(MAX_BATCH_SIZE);
            if !self.post(client, &pending[..count]).await {
                break;
            }
            pending.drain(..count);
        }
        if pending.is_empty() {
            return;
        }

        let mut requests = self.requests.lock().unwrap();
        pending.append(&mut requests);
        pending.truncate(MAX_BUFFERED);
        *requests = pending;
    }

    // Uploads one batch. Returns false if it is worth sending again later. Client
    // errors such as an invalid API key fail the same way every time, so retrying
    // them would only hold on to the memory.
    async fn post(&self, client: &Client, requests: &[RequestData]) -> bool {
        let payload = Payload {
            api_key: &self.api_key,
            requests,
            framework: "Rocket",
            privacy_level: self.privacy_level,
        };
        let url = format!("{}api/log-request", self.server_url);
        match client.post(url).json(&payload).send().await {
            Ok(res) => {
                let status = res.status().as_u16();
                status < 500 && status != 408 && status != 429
            }
            Err(_) => false,
        }
    }
}

// Uploads the buffer on a fixed interval until the last user of it is gone.
fn start_flushing(uploader: &Arc<Uploader>) {
    let uploader = Arc::downgrade(uploader);
    tokio::spawn(async move {
        let mut ticker = interval(FLUSH_INTERVAL);
        ticker.tick().await; // skip the immediate first tick
        loop {
            ticker.tick().await;
            let Some(uploader) = uploader.upgrade() else {
                return;
            };
            uploader.flush(&uploader.client).await;
        }
    });
}

#[rocket::async_trait]
impl Fairing for Analytics {
    fn info(&self) -> Info {
        Info {
            name: "API Analytics",
            kind: Kind::Ignite | Kind::Request | Kind::Response | Kind::Shutdown,
        }
    }

    async fn on_ignite(&self, rocket: rocket::Rocket<rocket::Build>) -> rocket::fairing::Result {
        start_flushing(self.uploader());
        Ok(rocket)
    }

    async fn on_request(&self, req: &mut Request<'_>, _data: &mut Data<'_>) {
        req.local_cache(|| Start::<Option<Instant>>(Some(Instant::now())));
    }

    async fn on_shutdown(&self, _rocket: &rocket::Rocket<rocket::Orbit>) {
        // Upload what is left on graceful shutdown so the tail of traffic is not
        // lost between the last interval flush and exit.
        let uploader = self.uploader();
        uploader.flush(&uploader.client).await;
    }

    async fn on_response<'r>(&self, req: &'r Request<'_>, res: &mut Response<'r>) {
        let start = &req.local_cache(|| Start::<Option<Instant>>(None)).0;

        let hostname = (self.config.get_hostname)(req);
        let ip_address = if self.config.privacy_level >= 2 {
            None
        } else {
            let val = (self.config.get_ip_address)(req);
            if val.is_empty() { None } else { Some(val) }
        };
        let method = req.method().to_string();
        let user_agent = (self.config.get_user_agent)(req);
        let path = (self.config.get_path)(req);
        let user_id = {
            let val = (self.config.get_user_id)(req);
            if val.is_empty() { None } else { Some(val) }
        };
        let response_time = start
            .map(|s| s.elapsed().as_millis().min(u32::MAX as u128) as u32)
            .unwrap_or(0);

        let request_data = RequestData {
            hostname,
            ip_address,
            path,
            user_agent,
            method,
            response_time,
            status: res.status().code,
            user_id,
            created_at: Utc::now().to_rfc3339(),
        };

        self.uploader().push(request_data);
    }
}

// Allows a route to access the start time
#[rocket::async_trait]
impl<'r> FromRequest<'r> for Start {
    type Error = ();

    async fn from_request(request: &'r Request<'_>) -> Outcome<Self, ()> {
        match &*request.local_cache(|| Start::<Option<Instant>>(None)) {
            Start(Some(start)) => Outcome::Success(Start(start.to_owned())),
            Start(None) => Outcome::Error((Status::InternalServerError, ())),
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    // A logger that answers each upload with the next status, then with 201.
    // Yields the number of requests in each upload it receives.
    fn fake_logger(statuses: &[u16]) -> (String, std::sync::mpsc::Receiver<usize>) {
        use std::io::{BufRead, BufReader, Read, Write};

        let listener = std::net::TcpListener::bind("127.0.0.1:0").unwrap();
        let url = format!("http://{}/", listener.local_addr().unwrap());
        let mut statuses = statuses.to_vec().into_iter();
        let (sender, receiver) = std::sync::mpsc::channel();
        std::thread::spawn(move || {
            for stream in listener.incoming() {
                let mut stream = BufReader::new(stream.unwrap());
                let mut length = 0;
                loop {
                    let mut line = String::new();
                    stream.read_line(&mut line).unwrap();
                    if let Some(value) = line.to_lowercase().strip_prefix("content-length:") {
                        length = value.trim().parse().unwrap();
                    }
                    if line.trim().is_empty() {
                        break;
                    }
                }
                let mut body = vec![0; length];
                stream.read_exact(&mut body).unwrap();
                let count = String::from_utf8(body).unwrap().matches("\"created_at\"").count();
                let _ = sender.send(count);
                let status = statuses.next().unwrap_or(201);
                write!(
                    stream.get_mut(),
                    "HTTP/1.1 {} X\r\nContent-Length: 0\r\nConnection: close\r\n\r\n",
                    status
                )
                .unwrap();
            }
        });
        (url, receiver)
    }

    fn request_data() -> RequestData {
        RequestData {
            hostname: String::new(),
            ip_address: None,
            path: String::from("/"),
            user_agent: String::new(),
            method: String::from("GET"),
            response_time: 0,
            status: 200,
            user_id: None,
            created_at: Utc::now().to_rfc3339(),
        }
    }

    fn uploader(url: String, count: usize) -> Uploader {
        let uploader = Uploader::new(String::from("key"), url, 0);
        for _ in 0..count {
            uploader.push(request_data());
        }
        uploader
    }

    fn buffered(uploader: &Uploader) -> usize {
        uploader.requests.lock().unwrap().len()
    }

    #[rocket::async_test]
    async fn test_flush_splits_uploads() {
        let (url, uploads) = fake_logger(&[]);
        let uploader = uploader(url, 4500);
        uploader.flush(&new_client()).await;
        assert_eq!(uploads.try_iter().collect::<Vec<_>>(), [2000, 2000, 500]);
        assert_eq!(buffered(&uploader), 0);
    }

    #[rocket::async_test]
    async fn test_flush_keeps_requests_after_temporary_failure() {
        for status in [408, 429, 500, 503] {
            let (url, uploads) = fake_logger(&[201, status]);
            let uploader = uploader(url, 4500);
            uploader.flush(&new_client()).await;
            assert_eq!(uploads.try_iter().collect::<Vec<_>>(), [2000, 2000]);
            assert_eq!(buffered(&uploader), 2500);
            uploader.flush(&new_client()).await;
            assert_eq!(uploads.try_iter().collect::<Vec<_>>(), [2000, 500]);
            assert_eq!(buffered(&uploader), 0);
        }
    }

    #[rocket::async_test]
    async fn test_flush_drops_rejected_requests() {
        let (url, uploads) = fake_logger(&[401]);
        let uploader = uploader(url, 10);
        uploader.flush(&new_client()).await;
        assert_eq!(uploads.try_iter().collect::<Vec<_>>(), [10]);
        assert_eq!(buffered(&uploader), 0);
    }

    #[test]
    fn test_buffer_is_bounded() {
        let uploader = uploader(String::from("http://127.0.0.1:9/"), MAX_BUFFERED + 5);
        assert_eq!(buffered(&uploader), MAX_BUFFERED);
        uploader.requests.lock().unwrap().clear();
    }
}
