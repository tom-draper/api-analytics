use axum::{body::Body, extract::ConnectInfo, http::Request, response::Response};
use chrono::Utc;
use std::future::Future;
use http::{
    header::{HeaderValue, HOST, USER_AGENT},
    Extensions, HeaderMap,
};
use reqwest::Client;
use serde::Serialize;
use std::{
    net::{IpAddr, SocketAddr},
    pin::Pin,
    sync::{Arc, Mutex, OnceLock},
    task::{Context, Poll},
    time::{Duration, Instant},
};
use tokio::time::interval;
use tower::{Layer, Service};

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

type StringMapper = dyn for<'a> Fn(&Request<Body>) -> String + Send + Sync;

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
            server_url: "https://www.apianalytics-server.com/".to_string(),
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

fn get_hostname(req: &Request<Body>) -> String {
    req.headers()
        .get(HOST)
        .map(|x| x.to_string())
        .unwrap_or_default()
}

fn get_ip_address(req: &Request<Body>) -> String {
    let headers = req.headers();
    let extensions = req.extensions();
    if let Some(val) = ip_from_cf_connecting_ip(headers) {
        return val.to_string();
    }
    if let Some(val) = ip_from_x_forwarded_for(headers) {
        return val.to_string();
    }
    if let Some(val) = ip_from_x_real_ip(headers) {
        return val.to_string();
    }
    if let Some(val) = ip_from_connect_info(extensions) {
        return val.to_string();
    }
    String::new()
}

fn ip_from_cf_connecting_ip(headers: &HeaderMap) -> Option<IpAddr> {
    headers
        .get("cf-connecting-ip")
        .and_then(|hv| hv.to_str().ok())
        .and_then(|s| s.trim().parse::<IpAddr>().ok())
}

fn ip_from_x_forwarded_for(headers: &HeaderMap) -> Option<IpAddr> {
    headers
        .get("x-forwarded-for")
        .and_then(|hv| hv.to_str().ok())
        .and_then(|s| s.split(',').find_map(|s| s.trim().parse::<IpAddr>().ok()))
}

fn ip_from_x_real_ip(headers: &HeaderMap) -> Option<IpAddr> {
    headers
        .get("x-real-ip")
        .and_then(|hv| hv.to_str().ok())
        .and_then(|s| s.parse::<IpAddr>().ok())
}

fn ip_from_connect_info(extensions: &Extensions) -> Option<IpAddr> {
    extensions
        .get::<ConnectInfo<SocketAddr>>()
        .map(|ConnectInfo(addr)| addr.ip())
}

fn get_path(req: &Request<Body>) -> String {
    req.uri().path().to_owned()
}

fn get_user_agent(req: &Request<Body>) -> String {
    req.headers()
        .get(USER_AGENT)
        .map(|x| x.to_string())
        .unwrap_or_default()
}

fn get_user_id(_req: &Request<Body>) -> String {
    String::new()
}

#[derive(Clone)]
pub struct Analytics {
    api_key: String,
    config: Config,
    uploader: Arc<OnceLock<Arc<FlushOnDrop>>>,
}

impl Analytics {
    pub fn new(api_key: String) -> Self {
        Self {
            api_key,
            config: Config::default(),
            uploader: Arc::new(OnceLock::new()),
        }
    }

    // The uploader is created from `layer`, after any `with_*` builder call has run,
    // so it uses the final server URL and privacy level. Creating it in `new` would
    // capture the defaults instead, sending data to the public server.
    fn uploader(&self) -> Arc<FlushOnDrop> {
        let uploader = self.uploader.get_or_init(|| {
            let uploader = Arc::new(Uploader::new(
                self.api_key.clone(),
                self.config.server_url.clone(),
                self.config.privacy_level,
            ));
            start_flushing(&uploader);
            Arc::new(FlushOnDrop(uploader))
        });
        Arc::clone(uploader)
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
        F: Fn(&Request<Body>) -> String + Send + Sync + 'static,
    {
        self.config.get_hostname = Arc::new(mapper);
        self
    }

    pub fn with_ip_address_mapper<F>(mut self, mapper: F) -> Self
    where
        F: Fn(&Request<Body>) -> String + Send + Sync + 'static,
    {
        self.config.get_ip_address = Arc::new(mapper);
        self
    }

    pub fn with_path_mapper<F>(mut self, mapper: F) -> Self
    where
        F: Fn(&Request<Body>) -> String + Send + Sync + 'static,
    {
        self.config.get_path = Arc::new(mapper);
        self
    }

    pub fn with_user_agent_mapper<F>(mut self, mapper: F) -> Self
    where
        F: Fn(&Request<Body>) -> String + Send + Sync + 'static,
    {
        self.config.get_user_agent = Arc::new(mapper);
        self
    }

    pub fn with_user_id_mapper<F>(mut self, mapper: F) -> Self
    where
        F: Fn(&Request<Body>) -> String + Send + Sync + 'static,
    {
        self.config.get_user_id = Arc::new(mapper);
        self
    }
}

impl<S> Layer<S> for Analytics {
    type Service = AnalyticsMiddleware<S>;

    fn layer(&self, inner: S) -> Self::Service {
        AnalyticsMiddleware {
            config: Arc::new(self.config.clone()),
            uploader: self.uploader(),
            inner,
        }
    }
}

#[derive(Clone)]
pub struct AnalyticsMiddleware<S> {
    config: Arc<Config>,
    uploader: Arc<FlushOnDrop>,
    inner: S,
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
            framework: "Axum",
            privacy_level: self.privacy_level,
        };
        let url = format!("{}api/log-request", self.server_url);
        match client.post(url).json(&payload).send().await {
            Ok(res) => {
                let status = res.status().as_u16();
                if !res.status().is_success() {
                    eprintln!(
                        "Failed to send analytics data. Server responded with status: {}",
                        status
                    );
                }
                status < 500 && status != 408 && status != 429
            }
            Err(err) => {
                eprintln!("Error sending analytics data: {}", err);
                false
            }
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
            if let Ok(runtime) = tokio::runtime::Builder::new_current_thread().enable_all().build() {
                runtime.block_on(uploader.flush(&new_client()));
            }
        })
        .join();
    }
}

impl<S> Service<Request<Body>> for AnalyticsMiddleware<S>
where
    S: Service<Request<Body>, Response = Response> + Clone + Send + Sync + 'static,
    S::Future: Send + 'static,
{
    type Response = S::Response;
    type Error = S::Error;
    type Future =
        Pin<Box<dyn Future<Output = Result<Self::Response, Self::Error>> + Send + 'static>>;

    fn poll_ready(&mut self, cx: &mut Context<'_>) -> Poll<Result<(), Self::Error>> {
        self.inner.poll_ready(cx)
    }

    fn call(&mut self, req: Request<Body>) -> Self::Future {
        let now = Instant::now();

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
        let uploader = Arc::clone(&self.uploader);

        let future = self.inner.call(req);

        Box::pin(async move {
            let res: Response = future.await?;
            let response_time = now.elapsed().as_millis().min(u32::MAX as u128) as u32;

            let request_data = RequestData {
                hostname,
                ip_address,
                path,
                user_agent,
                method,
                response_time,
                status: res.status().as_u16(),
                user_id,
                created_at: Utc::now().to_rfc3339(),
            };

            uploader.0.push(request_data);

            Ok(res)
        })
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::str::FromStr;

    fn make_headers(pairs: &[(&str, &str)]) -> HeaderMap {
        let mut map = HeaderMap::new();
        for (name, value) in pairs {
            map.insert(
                http::header::HeaderName::from_str(name).unwrap(),
                http::header::HeaderValue::from_str(value).unwrap(),
            );
        }
        map
    }

    #[test]
    fn test_cf_connecting_ip() {
        let headers = make_headers(&[("cf-connecting-ip", "203.0.113.1")]);
        assert_eq!(ip_from_cf_connecting_ip(&headers), Some("203.0.113.1".parse().unwrap()));
    }

    #[test]
    fn test_x_forwarded_for_single() {
        let headers = make_headers(&[("x-forwarded-for", "203.0.113.1")]);
        assert_eq!(ip_from_x_forwarded_for(&headers), Some("203.0.113.1".parse().unwrap()));
    }

    #[test]
    fn test_x_forwarded_for_returns_first_ip() {
        // First IP is the client; last is the closest proxy — must NOT use .rev()
        let headers = make_headers(&[("x-forwarded-for", "203.0.113.1, 10.0.0.1, 192.168.1.1")]);
        assert_eq!(ip_from_x_forwarded_for(&headers), Some("203.0.113.1".parse().unwrap()));
    }

    #[test]
    fn test_x_real_ip() {
        let headers = make_headers(&[("x-real-ip", "203.0.113.1")]);
        assert_eq!(ip_from_x_real_ip(&headers), Some("203.0.113.1".parse().unwrap()));
    }

    #[test]
    fn test_invalid_ip_returns_none() {
        let headers = make_headers(&[("x-real-ip", "not-an-ip")]);
        assert_eq!(ip_from_x_real_ip(&headers), None);
    }

    #[test]
    fn test_cf_takes_priority_over_forwarded() {
        let headers = make_headers(&[
            ("cf-connecting-ip", "1.1.1.1"),
            ("x-forwarded-for", "2.2.2.2"),
        ]);
        assert_eq!(ip_from_cf_connecting_ip(&headers), Some("1.1.1.1".parse().unwrap()));
        assert_eq!(ip_from_x_forwarded_for(&headers), Some("2.2.2.2".parse().unwrap()));
    }

    #[test]
    fn test_ipv6_address() {
        let headers = make_headers(&[("x-real-ip", "2001:db8::1")]);
        assert_eq!(ip_from_x_real_ip(&headers), Some("2001:db8::1".parse().unwrap()));
    }

    #[test]
    fn test_missing_header_returns_none() {
        let headers = HeaderMap::new();
        assert_eq!(ip_from_cf_connecting_ip(&headers), None);
        assert_eq!(ip_from_x_forwarded_for(&headers), None);
        assert_eq!(ip_from_x_real_ip(&headers), None);
    }

    #[test]
    fn builders_set_config_read_by_poller() {
        // The background poller reads server_url and privacy_level from
        // self.config when it starts (in `layer`), so the builders must be
        // reflected there. This also asserts `new` does not spawn: it runs
        // outside a tokio runtime, which would panic if `new` called
        // tokio::spawn — the original bug that captured the defaults early.
        let analytics = Analytics::new("test-key".to_string())
            .with_server_url("https://self-hosted.example".to_string())
            .with_privacy_level(2);

        assert_eq!(analytics.config.server_url, "https://self-hosted.example/");
        assert_eq!(analytics.config.privacy_level, 2);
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

    #[tokio::test]
    async fn test_flush_splits_uploads() {
        let (url, uploads) = fake_logger(&[]);
        let uploader = uploader(url, 4500);
        uploader.flush(&new_client()).await;
        assert_eq!(uploads.try_iter().collect::<Vec<_>>(), [2000, 2000, 500]);
        assert_eq!(buffered(&uploader), 0);
    }

    #[tokio::test]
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

    #[tokio::test]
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

    #[tokio::test]
    async fn test_drop_uploads_remaining_requests() {
        let (url, uploads) = fake_logger(&[]);
        let layer = Analytics::new(String::from("key")).with_server_url(url);
        let first = layer.layer(());
        let second = layer.layer(());
        first.uploader.0.push(request_data());
        second.uploader.0.push(request_data());
        drop((layer, first));
        assert!(uploads.try_recv().is_err());
        drop(second);
        assert_eq!(uploads.try_recv(), Ok(2));
    }
}
