# frozen_string_literal: true

require 'uri'
require 'net/http'
require 'json'
require 'time'

module Analytics
  class Middleware
    FLUSH_INTERVAL = 60
    # The most requests the logger stores from a single post; it silently
    # discards the rest.
    MAX_BATCH_SIZE = 2000
    # Bounds memory use during an outage or a burst of traffic. A full buffer is
    # five posts, which stays within the logger's limit of ten per minute for
    # each API key.
    MAX_BUFFERED = 5 * MAX_BATCH_SIZE

    def initialize(app, api_key, config = Config.new)
      @app = app
      @api_key = api_key
      @config = config
      @framework = "Middleware"
      @requests = []
      @last_posted = Time.now
      @mutex = Mutex.new
      @upload_mutex = Mutex.new
      @flusher_started = false
    end

    def call(env)
      start = Time.now
      begin
        status, headers, response = @app.call(env)
      rescue StandardError => e
        # The error response is produced further out, after this middleware.
        record(env, start, exception_status(e))
        raise
      end

      record(env, start, status)

      [status, headers, response]
    end

    # flush posts any buffered requests immediately. Exposed so an application
    # can drain the buffer from its own shutdown hook and avoid losing the final
    # batch on a graceful restart.
    def flush
      requests_to_post = nil
      @mutex.synchronize do
        unless @requests.empty?
          requests_to_post = @requests
          @requests = []
          @last_posted = Time.now
        end
      end
      upload(requests_to_post) if requests_to_post
    end

    private

    def record(env, start, status)
      # Collecting analytics must never break the host response, so any failure
      # in a data mapper or the buffer is swallowed here.
      begin
        ensure_flusher

        request_data = {
          hostname: @config.get_hostname.call(env),
          ip_address: get_ip_address(env),
          path: @config.get_path.call(env),
          user_agent: @config.get_user_agent.call(env),
          method: env['REQUEST_METHOD'],
          status: status,
          response_time: ((Time.now - start) * 1000).round,
          user_id: @config.get_user_id.call(env),
          created_at: Time.now.utc.iso8601
        }
        # Rack values are raw bytes. A single invalid one, which any client can
        # send, would make the whole batch fail to encode as JSON.
        request_data.transform_values! { |v| v.is_a?(String) ? v.dup.force_encoding('UTF-8').scrub : v }

        log_request(request_data)
      rescue StandardError
        # Best-effort: drop this request's analytics rather than raise.
      end
    end

    # exception_status is the status an unhandled exception is answered with.
    # Rails maps some exceptions to other statuses, such as RecordNotFound to 404.
    def exception_status(exception)
      return 500 unless defined?(::ActionDispatch::ExceptionWrapper)

      ::ActionDispatch::ExceptionWrapper.status_code_for_exception(exception.class.name)
    rescue StandardError
      500
    end

    # ensure_flusher lazily starts a background thread that flushes buffered
    # requests every FLUSH_INTERVAL seconds, so a partial batch is not held
    # indefinitely when traffic goes idle. It is started on the first request
    # (rather than at construction) so the thread lives in the worker process
    # after a forking server (e.g. Puma with preload) spawns it. Whatever is left
    # in the buffer is flushed when the process exits.
    def ensure_flusher
      return if @flusher_started

      @mutex.synchronize do
        return if @flusher_started

        @flusher_started = true
      end

      # A process forked from this one inherits the handler along with a copy of
      # the buffer, which it must not upload a second time.
      pid = Process.pid
      at_exit { flush if Process.pid == pid }

      Thread.new do
        loop do
          sleep(FLUSH_INTERVAL)
          begin
            flush
          rescue StandardError
            # Best-effort background flush.
          end
        end
      end
    end

    def get_ip_address(env)
      return nil if @config.privacy_level >= 2

      @config.get_ip_address.call(env)
    end

    # upload posts requests in batches the logger accepts in full, one upload at a
    # time. It stops at the first temporary failure, as the batches after it would
    # most likely fail too, and puts the unsent requests back to retry later.
    def upload(requests)
      @upload_mutex.synchronize do
        until requests.empty?
          break if post_requests(requests.first(MAX_BATCH_SIZE)) == :retry

          requests = requests.drop(MAX_BATCH_SIZE)
        end
      end
      return if requests.empty?

      @mutex.synchronize { @requests = (requests + @requests).first(MAX_BUFFERED) }
    end

    # post_requests uploads one batch and returns :retry after a temporary failure.
    def post_requests(requests)
      return if @api_key.to_s.empty?

      payload = {
        api_key: @api_key,
        requests: requests,
        framework: @framework,
        privacy_level: @config.privacy_level
      }

      url = @config.server_url.end_with?('/') ? @config.server_url + 'api/log-request' : @config.server_url + '/api/log-request'
      uri = URI(url)
      body = payload.to_json

      Net::HTTP.start(uri.host, uri.port, use_ssl: uri.scheme == 'https', open_timeout: 10, read_timeout: 10) do |http|
        request = Net::HTTP::Post.new(uri, 'Content-Type' => 'application/json')
        request.body = body
        response = http.request(request)
        # Client errors such as an invalid API key fail the same way every time,
        # so retrying them would only hold on to the memory.
        retry_later = response.code.to_i >= 500 || [408, 429].include?(response.code.to_i)
        retry_later ? :retry : nil
      end
    rescue SystemCallError, SocketError, IOError, Timeout::Error, OpenSSL::SSL::SSLError,
           Net::HTTPBadResponse, Net::ProtocolError
      :retry
    end

    def log_request(request_data)
      now = Time.now
      requests_to_post = nil

      @mutex.synchronize do
        @requests.push(request_data) if @requests.length < MAX_BUFFERED
        if (now - @last_posted) > 60.0
          requests_to_post = @requests.dup
          @requests = []
          @last_posted = now
        end
      end

      Thread.new { upload(requests_to_post) } if requests_to_post
    end
  end

  Config = Struct.new(:privacy_level, :server_url, :get_path, :get_ip_address, :get_hostname, :get_user_agent, :get_user_id) do
    def initialize(
      privacy_level = 0,
      server_url = 'https://www.apianalytics-server.com',
      # REQUEST_PATH is only set by some servers; the other two are part of Rack.
      get_path = ->(env) { env['REQUEST_PATH'] || "#{env['SCRIPT_NAME']}#{env['PATH_INFO']}" },
      get_ip_address = lambda { |env|
        env['HTTP_CF_CONNECTING_IP'] ||
          (env['HTTP_X_FORWARDED_FOR'] && env['HTTP_X_FORWARDED_FOR'].split(',').first&.strip) ||
          env['HTTP_X_REAL_IP'] ||
          env['REMOTE_ADDR']
      },
      get_hostname = ->(env) { env['HTTP_HOST'] },
      get_user_agent = ->(env) { env['HTTP_USER_AGENT'] },
      get_user_id = ->(_env) { nil }
    )
      self.privacy_level = privacy_level
      self.server_url = server_url
      self.get_path = get_path
      self.get_ip_address = get_ip_address
      self.get_hostname = get_hostname
      self.get_user_agent = get_user_agent
      self.get_user_id = get_user_id
    end
  end

  class Rails < Middleware
    def initialize(app, api_key, config = Config.new)
      super(app, api_key, config)
      @framework = "Rails"
    end
  end

  class Sinatra < Middleware
    def initialize(app, api_key, config = Config.new)
      super(app, api_key, config)
      @framework = "Sinatra"
    end
  end
end
