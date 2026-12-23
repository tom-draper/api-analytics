CREATE TABLE IF NOT EXISTS users (
    api_key uuid NOT NULL PRIMARY KEY,
    user_id uuid NOT NULL,
    created_at timestamp with time zone,
    last_accessed timestamp with time zone
);

CREATE TABLE IF NOT EXISTS requests (
    request_id bigserial PRIMARY KEY,
    api_key uuid NOT NULL,
    method smallint NOT NULL,
    created_at timestamp with time zone NOT NULL,
    path character varying(255) NOT NULL,
    status smallint NOT NULL,
    response_time smallint NOT NULL,
    framework smallint NOT NULL,
    hostname character varying(255),
    ip_address cidr,
    location character varying(2),
    user_id character varying(255),
    user_agent_id integer,
    user_hash character varying(32),
    referrer character varying(255)
);

CREATE TABLE IF NOT EXISTS user_agents (
    id serial PRIMARY KEY,
    user_agent character varying(255) UNIQUE
);

CREATE TABLE IF NOT EXISTS monitor (
    api_key uuid NOT NULL,
    url character varying(255) NOT NULL,
    secure boolean,
    ping boolean,
    created_at timestamp with time zone,
    PRIMARY KEY (api_key, url)
);

CREATE TABLE IF NOT EXISTS pings (
    api_key uuid NOT NULL,
    url character varying(255) NOT NULL,
    response_time integer,
    status smallint,
    created_at timestamp with time zone NOT NULL,
    PRIMARY KEY (api_key, url, created_at)
);

ALTER TABLE ONLY requests
    ADD CONSTRAINT requests_user_agent_id_fkey
    FOREIGN KEY (user_agent_id) REFERENCES user_agents(id);

CREATE INDEX IF NOT EXISTS api_key_index ON requests USING hash (api_key);

-- The dashboard and /data endpoints filter by api_key and page in
-- (created_at, request_id) order. This index serves both the filter and the
-- sort, so paging no longer sorts every one of a user's requests.
CREATE INDEX IF NOT EXISTS requests_api_key_created_at_index ON requests (api_key, created_at, request_id);

-- The dashboard and monitor endpoints look users up by user_id.
CREATE INDEX IF NOT EXISTS users_user_id_index ON users (user_id);
