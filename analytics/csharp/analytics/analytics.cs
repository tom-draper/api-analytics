namespace Analytics;

using Microsoft.AspNetCore.Builder;
using Microsoft.AspNetCore.Http;
using Microsoft.Extensions.DependencyInjection;
using Microsoft.Extensions.Hosting;
using Microsoft.Extensions.Logging;
using System.Collections.Concurrent;
using System.Diagnostics;
using System.Text;
using System.Text.Json;
using System.Text.Json.Serialization;

public class Config
{
    public Func<HttpContext, string>? GetPath { get; set; } = null;
    public Func<HttpContext, string>? GetIPAddress { get; set; } = null;
    public Func<HttpContext, string>? GetHostname { get; set; } = null;
    public Func<HttpContext, string>? GetUserAgent { get; set; } = null;
    public Func<HttpContext, string>? GetUserID { get; set; } = null;
    public int PrivacyLevel { get; set; } = 0;
    public string ServerUrl { get; set; } = "https://www.apianalytics-server.com/";
}

public class AnalyticsService : IDisposable
{
    private readonly string _apiKey;
    private readonly Config _config;
    private readonly ILogger<AnalyticsService> _logger;
    private readonly HttpClient _httpClient;
    private readonly ConcurrentQueue<RequestData> _requests = new();
    // The batch being uploaded, kept until the logger accepts or rejects it.
    // Only accessed while holding _flushSemaphore.
    private List<RequestData> _unsent = new();
    private readonly Timer _flushTimer;
    private readonly SemaphoreSlim _flushSemaphore = new(1, 1);
    private bool _disposed = false;
    private static readonly TimeSpan FlushInterval = TimeSpan.FromSeconds(60);
    private static readonly TimeSpan HttpTimeout = TimeSpan.FromSeconds(10);
    // The most requests the logger stores from a single post; it silently
    // discards the rest.
    private const int MaxBatchSize = 2000;
    // Bounds memory use during an outage or a burst of traffic. A full buffer is
    // five posts, which stays within the logger's limit of ten per minute for
    // each API key.
    private const int MaxBuffered = 5 * MaxBatchSize;

    public AnalyticsService(string apiKey, Config config, ILogger<AnalyticsService> logger)
    {
        _apiKey = apiKey ?? throw new ArgumentNullException(nameof(apiKey));
        _config = config ?? throw new ArgumentNullException(nameof(config));
        _logger = logger ?? throw new ArgumentNullException(nameof(logger));

        _httpClient = new HttpClient()
        {
            Timeout = HttpTimeout
        };

        _flushTimer = new Timer(async _ => await FlushRequestsAsync(), null, FlushInterval, FlushInterval);
    }

    private string GetEndpointUrl()
    {
        var baseUrl = _config.ServerUrl.TrimEnd('/');
        return baseUrl + "/api/log-request";
    }

    private struct Payload
    {
        [JsonPropertyName("api_key")]
        public string ApiKey { get; set; }

        [JsonPropertyName("requests")]
        public List<RequestData> Requests { get; set; }

        [JsonPropertyName("framework")]
        public string Framework { get; set; }

        [JsonPropertyName("privacy_level")]
        public int PrivacyLevel { get; set; }
    }

    public struct RequestData
    {
        [JsonPropertyName("hostname")]
        public string Hostname { get; set; }

        [JsonPropertyName("ip_address")]
        public string? IPAddress { get; set; }

        [JsonPropertyName("user_agent")]
        public string UserAgent { get; set; }

        [JsonPropertyName("path")]
        public string Path { get; set; }

        [JsonPropertyName("method")]
        public string Method { get; set; }

        [JsonPropertyName("response_time")]
        public int ResponseTime { get; set; }

        [JsonPropertyName("status")]
        public int Status { get; set; }

        [JsonPropertyName("user_id")]
        public string? UserID { get; set; }

        [JsonPropertyName("created_at")]
        public string CreatedAt { get; set; }

        public override readonly string ToString()
        {
            return JsonSerializer.Serialize(this);
        }
    }

    // Uploads one batch. Returns false after a temporary failure, when the batch
    // should be kept and tried again later.
    private async Task<bool> PostRequestsAsync(List<RequestData> requests)
    {
        if (string.IsNullOrEmpty(_apiKey) || requests.Count == 0)
            return true;

        var payload = new Payload
        {
            ApiKey = _apiKey,
            Requests = requests,
            Framework = "ASP.NET Core",
            PrivacyLevel = _config.PrivacyLevel
        };

        try
        {
            var json = JsonSerializer.Serialize(payload);
            using var content = new StringContent(json, Encoding.UTF8, "application/json");

            using var response = await _httpClient.PostAsync(GetEndpointUrl(), content);

            if (!response.IsSuccessStatusCode)
            {
                _logger.LogWarning("Failed to post analytics data. Status: {StatusCode}, Reason: {ReasonPhrase}",
                    response.StatusCode, response.ReasonPhrase);

                // Client errors such as an invalid API key fail the same way every
                // time, so retrying them would only hold on to the memory.
                var status = (int)response.StatusCode;
                return status is >= 400 and < 500 and not 408 and not 429;
            }

            _logger.LogDebug("Successfully posted {Count} analytics requests", requests.Count);
            return true;
        }
        catch (TaskCanceledException ex) when (ex.InnerException is TimeoutException)
        {
            _logger.LogWarning("Timeout occurred while posting analytics data: {Message}", ex.Message);
            return false;
        }
        catch (HttpRequestException ex)
        {
            _logger.LogWarning("HTTP error occurred while posting analytics data: {Message}", ex.Message);
            return false;
        }
        catch (Exception ex)
        {
            // Not a network failure, so it would most likely happen again.
            _logger.LogError(ex, "Unexpected error occurred while posting analytics data");
            return true;
        }
    }

    // Uploads everything buffered, in batches the logger accepts in full. Stops at
    // the first temporary failure, as the batches after it would most likely fail
    // too. The caller must hold _flushSemaphore.
    private async Task PostBufferedAsync()
    {
        // Take only what is buffered now. Requests logged during an upload wait for
        // the next flush, or busy traffic would cause a stream of small posts.
        var remaining = _requests.Count;
        while (remaining > 0 || _unsent.Count > 0)
        {
            while (_unsent.Count < MaxBatchSize && remaining > 0 && _requests.TryDequeue(out var request))
            {
                _unsent.Add(request);
                remaining--;
            }

            if (!await PostRequestsAsync(_unsent))
                return;

            _unsent = new List<RequestData>();
        }
    }

    private async Task FlushRequestsAsync()
    {
        if (!_flushSemaphore.Wait(0)) // Non-blocking wait
            return; // A flush is already in progress, skip this tick.

        try
        {
            await PostBufferedAsync();
        }
        catch (Exception ex)
        {
            _logger.LogError(ex, "Error occurred during timed flush of analytics data.");
        }
        finally
        {
            _flushSemaphore.Release();
        }
    }

    public void LogRequest(RequestData requestData)
    {
        if (string.IsNullOrEmpty(_apiKey) || _requests.Count >= MaxBuffered)
            return;

        _requests.Enqueue(requestData);
    }

    public RequestData CreateRequestData(HttpContext context, long responseTimeMs, DateTime createdAt)
    {
        return new RequestData
        {
            Hostname = GetHostname(context),
            IPAddress = GetIPAddress(context),
            UserAgent = GetUserAgent(context),
            Path = GetPath(context),
            Method = context.Request.Method,
            ResponseTime = (int)responseTimeMs,
            Status = context.Response.StatusCode,
            UserID = GetUserID(context),
            CreatedAt = createdAt.ToString("yyyy-MM-dd'T'HH:mm:ss.fffK")
        };
    }

    private string? GetIPAddress(HttpContext context)
    {
        if (_config.PrivacyLevel >= 2)
            return null;

        try
        {
            if (_config.GetIPAddress != null)
                return _config.GetIPAddress.Invoke(context);

            var cfConnectingIp = context.Request.Headers["CF-Connecting-IP"].FirstOrDefault();
            if (!string.IsNullOrEmpty(cfConnectingIp))
                return cfConnectingIp;

            var forwardedFor = context.Request.Headers["X-Forwarded-For"].FirstOrDefault();
            if (!string.IsNullOrEmpty(forwardedFor))
            {
                var firstIp = forwardedFor.Split(',')[0].Trim();
                if (!string.IsNullOrEmpty(firstIp))
                    return firstIp;
            }

            var realIp = context.Request.Headers["X-Real-IP"].FirstOrDefault();
            if (!string.IsNullOrEmpty(realIp))
                return realIp;

            return context.Connection.RemoteIpAddress?.ToString();
        }
        catch
        {
            return null;
        }
    }

    private string GetHostname(HttpContext context)
    {
        try
        {
            if (_config.GetHostname != null)
                return _config.GetHostname.Invoke(context) ?? "";
            return context.Request.Host.ToString();
        }
        catch
        {
            return "";
        }
    }

    private string GetUserAgent(HttpContext context)
    {
        try
        {
            if (_config.GetUserAgent != null)
                return _config.GetUserAgent.Invoke(context) ?? "";
            return context.Request.Headers.UserAgent.ToString();
        }
        catch
        {
            return "";
        }
    }

    private string GetPath(HttpContext context)
    {
        try
        {
            if (_config.GetPath != null)
                return _config.GetPath.Invoke(context) ?? "";
            return context.Request.Path.ToString();
        }
        catch
        {
            return "";
        }
    }

    private string? GetUserID(HttpContext context)
    {
        try
        {
            if (_config.GetUserID != null)
                return _config.GetUserID.Invoke(context);
            return null;
        }
        catch
        {
            return null;
        }
    }

    public async Task FlushAsync()
    {
        await _flushSemaphore.WaitAsync();
        try
        {
            await PostBufferedAsync();
        }
        finally
        {
            _flushSemaphore.Release();
        }
    }

    public void Dispose()
    {
        if (!_disposed)
        {
            _flushTimer?.Dispose();
            _httpClient?.Dispose();
            _flushSemaphore?.Dispose();
            _disposed = true;
        }
    }
}

public class AnalyticsMiddleware
{
    private readonly RequestDelegate _next;
    private readonly AnalyticsService _analyticsService;
    private readonly ILogger<AnalyticsMiddleware> _logger;

    public AnalyticsMiddleware(RequestDelegate next, AnalyticsService analyticsService, ILogger<AnalyticsMiddleware> logger)
    {
        _next = next ?? throw new ArgumentNullException(nameof(next));
        _analyticsService = analyticsService ?? throw new ArgumentNullException(nameof(analyticsService));
        _logger = logger ?? throw new ArgumentNullException(nameof(logger));
    }

    public async Task InvokeAsync(HttpContext context)
    {
        var watch = Stopwatch.StartNew();
        var createdAt = DateTime.UtcNow;
        int? exceptionStatus = null;

        try
        {
            await _next(context);
        }
        catch (Exception ex)
        {
            // The response is only given its error status after the exception has
            // left this middleware, so at this point it still reads 200.
            if (!context.Response.HasStarted)
                exceptionStatus = ex is BadHttpRequestException badRequest
                    ? badRequest.StatusCode
                    : StatusCodes.Status500InternalServerError;
            throw;
        }
        finally
        {
            watch.Stop();

            try
            {
                var requestData = _analyticsService.CreateRequestData(context, watch.ElapsedMilliseconds, createdAt);
                if (exceptionStatus.HasValue)
                    requestData.Status = exceptionStatus.Value;
                _analyticsService.LogRequest(requestData);
            }
            catch (Exception ex)
            {
                _logger.LogError(ex, "Error occurred while logging analytics data");
            }
        }
    }
}

public static class AnalyticsExtensions
{
    public static IApplicationBuilder UseAnalytics(this IApplicationBuilder app, string apiKey, Config? config = null)
    {
        if (string.IsNullOrEmpty(apiKey))
            throw new ArgumentException("API key cannot be null or empty", nameof(apiKey));

        var loggerFactory = app.ApplicationServices.GetRequiredService<ILoggerFactory>();
        var serviceLogger = loggerFactory.CreateLogger<AnalyticsService>();
        var analyticsService = new AnalyticsService(apiKey, config ?? new Config(), serviceLogger);

        var appLifetime = app.ApplicationServices.GetRequiredService<IHostApplicationLifetime>();
        appLifetime.ApplicationStopping.Register(() =>
        {
            try
            {
                loggerFactory.CreateLogger<AnalyticsService>()
                    .LogInformation("Analytics service is stopping, flushing remaining data...");
                analyticsService.FlushAsync().GetAwaiter().GetResult();
            }
            catch (Exception ex)
            {
                loggerFactory.CreateLogger<AnalyticsService>()
                    .LogError(ex, "Error occurred while flushing analytics data during shutdown");
            }
            finally
            {
                analyticsService.Dispose();
            }
        });

        var middlewareLogger = loggerFactory.CreateLogger<AnalyticsMiddleware>();
        return app.Use(async (context, next) =>
        {
            var middleware = new AnalyticsMiddleware(
                async (ctx) => await next(),
                analyticsService,
                middlewareLogger
            );
            await middleware.InvokeAsync(context);
        });
    }
}
