use actix_web::{
    rt::{spawn, time::interval},
    dev::{forward_ready, Service, ServiceRequest, ServiceResponse, Transform},
    http::header::{HeaderValue, HOST, USER_AGENT},
    Error,
};
use chrono::Utc;
use futures::future::LocalBoxFuture;
use reqwest::Client;
use serde::Serialize;
use std::collections::HashMap;
use std::sync::{Arc, Mutex, OnceLock, Weak};
use std::{
    future::{ready, Ready},
    time::{Duration, Instant},
};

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

type StringMapper = dyn for<'a> Fn(&ServiceRequest) -> String + Send + Sync;

#[derive(Clone)]
struct Config {
    privacy_level: i32,
    server_url: String,
    get_hostname: Arc<StringMapper>,
    get_ip_address: Arc<StringMapper>,
    get_path: Arc<StringMapper>,
    get_user_agent: Arc<StringMapper>,
    get_user_id: Arc<StringMapper>,
}

impl Default for Config {
    fn default() -> Self {
        Self {
            privacy_level: 0,
            server_url: String::from("https://www.apianalytics-server.com/"),
            get_hostname: Arc::new(get_hostname),
            get_ip_address: Arc::new(get_ip_address),
            get_path: Arc::new(get_path),
            get_user_agent: Arc::new(get_user_agent),
            get_user_id: Arc::new(get_user_id),
        }
    }
}

pub trait HeaderValueExt {
    fn to_string(&self) -> String;
}

impl HeaderValueExt for HeaderValue {
    fn to_string(&self) -> String {
        self.to_str().unwrap_or_default().to_string()
    }
}

fn get_hostname(req: &ServiceRequest) -> String {
    req.headers()
        .get(HOST)
        .map(|x| x.to_string())
        .unwrap_or_default()
}

fn get_ip_address(req: &ServiceRequest) -> String {
    let headers = req.headers();

    if let Some(val) = headers
        .get("cf-connecting-ip")
        .and_then(|v| v.to_str().ok())
        .map(|s| s.trim().to_owned())
        .filter(|s| !s.is_empty())
    {
        return val;
    }

    if let Some(val) = headers
        .get("x-forwarded-for")
        .and_then(|v| v.to_str().ok())
        .and_then(|s| s.split(',').next())
        .map(|s| s.trim().to_owned())
        .filter(|s| !s.is_empty())
    {
        return val;
    }

    if let Some(val) = headers
        .get("x-real-ip")
        .and_then(|v| v.to_str().ok())
        .map(|s| s.trim().to_owned())
        .filter(|s| !s.is_empty())
    {
        return val;
    }

    req.peer_addr()
        .map(|addr| addr.ip().to_string())
        .unwrap_or_default()
}

fn get_path(req: &ServiceRequest) -> String {
    req.path().to_string()
}

fn get_user_agent(req: &ServiceRequest) -> String {
    req.headers()
        .get(USER_AGENT)
        .map(|x| x.to_string())
        .unwrap_or_default()
}

fn get_user_id(_req: &ServiceRequest) -> String {
    String::new()
}

pub struct Analytics {
    api_key: String,
    config: Config,
}

impl Analytics {
    pub fn new(api_key: String) -> Self {
        Self {
            api_key,
            config: Config::default(),
        }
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
        F: Fn(&ServiceRequest) -> String + Send + Sync + 'static,
    {
        self.config.get_hostname = Arc::new(mapper);
        self
    }

    pub fn with_ip_address_mapper<F>(mut self, mapper: F) -> Self
    where
        F: Fn(&ServiceRequest) -> String + Send + Sync + 'static,
    {
        self.config.get_ip_address = Arc::new(mapper);
        self
    }

    pub fn with_path_mapper<F>(mut self, mapper: F) -> Self
    where
        F: Fn(&ServiceRequest) -> String + Send + Sync + 'static,
    {
        self.config.get_path = Arc::new(mapper);
        self
    }

    pub fn with_user_agent_mapper<F>(mut self, mapper: F) -> Self
    where
        F: Fn(&ServiceRequest) -> String + Send + Sync + 'static,
    {
        self.config.get_user_agent = Arc::new(mapper);
        self
    }

    pub fn with_user_id_mapper<F>(mut self, mapper: F) -> Self
    where
        F: Fn(&ServiceRequest) -> String + Send + Sync + 'static,
    {
        self.config.get_user_id = Arc::new(mapper);
        self
    }
}

impl<S, B> Transform<S, ServiceRequest> for Analytics
where
    S: Service<ServiceRequest, Response = ServiceResponse<B>, Error = Error>,
    S::Future: 'static,
    B: 'static,
{
    type Response = ServiceResponse<B>;
    type Error = Error;
    type InitError = ();
    type Transform = AnalyticsMiddleware<S>;
    type Future = Ready<Result<Self::Transform, Self::InitError>>;

    fn new_transform(&self, service: S) -> Self::Future {
        let uploader = shared_uploader(&self.api_key, &self.config);
        // Every worker runs a timer, as any of them may stop before the others.
        start_flushing(&uploader.0);

        ready(Ok(AnalyticsMiddleware {
            config: Arc::new(self.config.clone()),
            uploader,
            service,
        }))
    }
}

pub struct AnalyticsMiddleware<S> {
    config: Arc<Config>,
    uploader: Arc<FlushOnDrop>,
    service: S,
}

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
    last_flushed: Mutex<Instant>,
}

impl Uploader {
    fn new(api_key: String, server_url: String, privacy_level: i32) -> Self {
        Self {
            api_key,
            server_url,
            privacy_level,
            client: new_client(),
            requests: Mutex::new(Vec::new()),
            last_flushed: Mutex::new(Instant::now()),
        }
    }

    fn push(&self, request: RequestData) {
        let mut requests = self.requests.lock().unwrap();
        if requests.len() < MAX_BUFFERED {
            requests.push(request);
        }
    }

    // Whether a flush is due, in which case the caller must do it. The timers of the
    // workers fire together, and only the first of them should flush. The margin
    // allows for a timer firing slightly early relative to the last one.
    fn claim_flush(&self) -> bool {
        let mut last_flushed = self.last_flushed.lock().unwrap();
        if last_flushed.elapsed() + Duration::from_secs(5) < FLUSH_INTERVAL {
            return false;
        }
        *last_flushed = Instant::now();
        true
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
            framework: "Actix",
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
    spawn(async move {
        let mut ticker = interval(FLUSH_INTERVAL);
        ticker.tick().await; // skip the immediate first tick
        loop {
            ticker.tick().await;
            let Some(uploader) = uploader.upgrade() else {
                return;
            };
            if uploader.claim_flush() {
                uploader.flush(&uploader.client).await;
            }
        }
    });
}

// Shares an uploader between everything that records requests. When the last of
// them is gone, which is when the server has shut down gracefully, it uploads what
// is left in the buffer.
struct FlushOnDrop(Arc<Uploader>);

impl Drop for FlushOnDrop {
    fn drop(&mut self) {
        if self.0.requests.lock().map_or(true, |requests| requests.is_empty()) {
            return;
        }

        // Drop cannot be async and may run on a runtime worker thread, so perform
        // the final upload on a dedicated thread with its own runtime and wait for
        // it. A fresh client avoids reusing a pool tied to the stopping runtime.
        let uploader = Arc::clone(&self.0);
        let _ = std::thread::spawn(move || {
            if let Ok(runtime) = actix_web::rt::Runtime::new() {
                runtime.block_on(uploader.flush(&new_client()));
            }
        })
        .join();
    }
}

type UploaderKey = (String, String, i32);

// Actix builds the app, and so this middleware, once per worker. The workers share
// one uploader, as uploading separately would exceed the logger's limit on uploads
// per API key on a machine with many cores.
fn shared_uploader(api_key: &str, config: &Config) -> Arc<FlushOnDrop> {
    static UPLOADERS: OnceLock<Mutex<HashMap<UploaderKey, Weak<FlushOnDrop>>>> = OnceLock::new();

    let key = (
        api_key.to_owned(),
        config.server_url.clone(),
        config.privacy_level,
    );
    let mut uploaders = UPLOADERS.get_or_init(Default::default).lock().unwrap();
    if let Some(uploader) = uploaders.get(&key).and_then(Weak::upgrade) {
        return uploader;
    }

    let uploader = Arc::new(FlushOnDrop(Arc::new(Uploader::new(
        key.0.clone(),
        key.1.clone(),
        key.2,
    ))));
    uploaders.insert(key, Arc::downgrade(&uploader));
    uploader
}

impl<S, B> Service<ServiceRequest> for AnalyticsMiddleware<S>
where
    S: Service<ServiceRequest, Response = ServiceResponse<B>, Error = Error>,
    S::Future: 'static,
    B: 'static,
{
    type Response = ServiceResponse<B>;
    type Error = Error;
    type Future = LocalBoxFuture<'static, Result<Self::Response, Self::Error>>;

    forward_ready!(service);

    fn call(&self, req: ServiceRequest) -> Self::Future {
        let start = Instant::now();

        let uploader = Arc::clone(&self.uploader);
        let hostname = (self.config.get_hostname)(&req);
        let ip_address = if self.config.privacy_level >= 2 {
            None
        } else {
            let val = (self.config.get_ip_address)(&req);
            if val.is_empty() { None } else { Some(val) }
        };
        let path = (self.config.get_path)(&req);
        let method = req.method().to_string();
        let user_agent = (self.config.get_user_agent)(&req);
        let user_id = {
            let val = (self.config.get_user_id)(&req);
            if val.is_empty() { None } else { Some(val) }
        };

        let future = self.service.call(req);

        Box::pin(async move {
            let res = future.await;
            // An error returned by an inner middleware is only turned into a
            // response further out, with this status.
            let status = match &res {
                Ok(res) => res.status(),
                Err(err) => err.as_response_error().status_code(),
            };
            let response_time = start.elapsed().as_millis().min(u32::MAX as u128) as u32;

            let request_data = RequestData {
                hostname,
                ip_address,
                path,
                user_agent,
                method,
                response_time,
                status: status.as_u16(),
                user_id,
                created_at: Utc::now().to_rfc3339(),
            };

            uploader.0.push(request_data);

            res
        })
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use actix_web::test::TestRequest;

    #[test]
    fn test_get_ip_cf_connecting_ip() {
        let req = TestRequest::get()
            .insert_header(("cf-connecting-ip", "203.0.113.1"))
            .insert_header(("x-forwarded-for", "10.0.0.1"))
            .to_srv_request();
        assert_eq!(get_ip_address(&req), "203.0.113.1");
    }

    #[test]
    fn test_get_ip_x_forwarded_for_first() {
        let req = TestRequest::get()
            .insert_header(("x-forwarded-for", "203.0.113.1, 10.0.0.1"))
            .to_srv_request();
        assert_eq!(get_ip_address(&req), "203.0.113.1");
    }

    #[test]
    fn test_get_ip_x_real_ip() {
        let req = TestRequest::get()
            .insert_header(("x-real-ip", "203.0.113.1"))
            .to_srv_request();
        assert_eq!(get_ip_address(&req), "203.0.113.1");
    }

    #[test]
    fn test_get_ip_empty_when_no_headers() {
        let req = TestRequest::get().to_srv_request();
        // No proxy headers and no peer addr in test context
        let ip = get_ip_address(&req);
        // Either empty or a loopback — just assert it doesn't panic
        let _ = ip;
    }

    #[test]
    fn test_get_hostname() {
        let req = TestRequest::get()
            .insert_header(("host", "example.com"))
            .to_srv_request();
        assert_eq!(get_hostname(&req), "example.com");
    }

    #[test]
    fn test_get_path() {
        let req = TestRequest::get().uri("/api/users").to_srv_request();
        assert_eq!(get_path(&req), "/api/users");
    }

    #[test]
    fn test_get_user_agent() {
        let req = TestRequest::get()
            .insert_header(("user-agent", "TestAgent/1.0"))
            .to_srv_request();
        assert_eq!(get_user_agent(&req), "TestAgent/1.0");
    }

    #[test]
    fn test_get_user_id_default_empty() {
        let req = TestRequest::get().to_srv_request();
        assert_eq!(get_user_id(&req), "");
    }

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

    #[actix_web::test]
    async fn test_flush_splits_uploads() {
        let (url, uploads) = fake_logger(&[]);
        let uploader = uploader(url, 4500);
        uploader.flush(&new_client()).await;
        assert_eq!(uploads.try_iter().collect::<Vec<_>>(), [2000, 2000, 500]);
        assert_eq!(buffered(&uploader), 0);
    }

    #[actix_web::test]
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

    #[actix_web::test]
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

    #[test]
    fn test_workers_share_an_uploader() {
        let (url, uploads) = fake_logger(&[]);
        let analytics = || Analytics::new(String::from("key")).with_server_url(url.clone());
        let first = shared_uploader("key", &analytics().config);
        let second = shared_uploader("key", &analytics().config);
        let other = shared_uploader("other", &analytics().config);
        assert!(!Arc::ptr_eq(&first, &other));
        first.0.push(request_data());
        second.0.push(request_data());
        drop(first);
        assert!(uploads.try_recv().is_err());
        drop(second);
        assert_eq!(uploads.try_recv(), Ok(2));
    }

    #[test]
    fn test_one_worker_flushes_per_interval() {
        let uploader = uploader(String::from("http://127.0.0.1:9/"), 0);
        assert!(!uploader.claim_flush());
        *uploader.last_flushed.lock().unwrap() -= FLUSH_INTERVAL;
        assert!(uploader.claim_flush());
        assert!(!uploader.claim_flush());
    }
}
