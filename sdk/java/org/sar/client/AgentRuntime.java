package org.sar.client;

import android.net.LocalSocket;
import android.net.LocalSocketAddress;

import org.json.JSONArray;
import org.json.JSONException;
import org.json.JSONObject;

import java.io.BufferedInputStream;
import java.io.ByteArrayOutputStream;
import java.io.Closeable;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.nio.charset.StandardCharsets;
import java.util.Map;

/**
 * Client for the System Agent Runtime contract (version 1.0). Canonical source: sdk/java in the System Agent
 * Runtime repository. Apps copy this one file; it has no dependencies beyond the Android framework.
 *
 * <p>A compatible app declares {@code <uses-permission android:name="org.sar.permission.USE_AGENT_RUNTIME"/>}.
 * Typical use, on a background thread:
 * <pre>
 *   if (!AgentRuntime.isPresent()) return;               // FR-DEV-01: detect before asking
 *   AgentRuntime rt = new AgentRuntime("main");
 *   if (!"allowed".equals(rt.requestConsent(120_000).optString("decision"))) return;
 *   rt.createEnv();
 *   rt.exec("echo hello", 30_000);
 *   rt.startTask("server", new String[]{"node", "server.js"}, "rearm", "server");
 * </pre>
 * Every call can fail with {@link RuntimeError}; its {@code code} is one of the contract conditions:
 * denied, paused, user-controlled, resource-limited, unavailable, interrupted, display-session-crashed,
 * browser-crashed, unsupported, incompatible, not-found, bad-request, failed.
 */
public final class AgentRuntime {
    public static final String SOCKET = "/dev/socket/sard";
    public static final String CONTRACT = "1.0";

    /** A runtime condition, distinct from an ordinary command failure (which is a successful exec with a non-zero exit). */
    public static final class RuntimeError extends IOException {
        public final String code;
        public RuntimeError(String code, String message) { super(code + ": " + message); this.code = code; }
    }

    private final String agent;

    /** @param agent the Agent name inside this app; each name is a separate identity with its own consent and environment. */
    public AgentRuntime(String agent) { this.agent = agent == null ? "default" : agent; }

    public String agentName() { return agent; }

    // ---- detection ----

    public static boolean isPresent() { return new java.io.File(SOCKET).exists(); }

    /** Runtime presence, contract version, device support, graphical capability and whether this app is compatible. */
    public static JSONObject hello() throws IOException { return request(obj("op", "hello")); }

    // ---- identity and consent ----

    public JSONObject register() throws IOException { return call("register"); }

    /** Shows the system Allow / Deny prompt if the user has not decided; waits up to waitMs for the answer. */
    public JSONObject requestConsent(long waitMs) throws IOException { return call("consent.request", "waitMs", waitMs); }

    public JSONObject status() throws IOException { return call("status"); }

    /** Asks the user (system prompt) to delete this Agent's environment. */
    public JSONObject requestDelete(long waitMs) throws IOException { return call("delete", "waitMs", waitMs); }

    // ---- environment and commands ----

    /** Creates the environment or returns the existing one ({@code created} tells which). */
    public JSONObject createEnv() throws IOException { return call("env.create"); }

    /** Runs {@code bash -lc cmd}; returns exit, stdout, stderr, truncated. */
    public JSONObject exec(String cmd, long timeoutMs) throws IOException { return call("exec", "cmd", cmd, "timeoutMs", timeoutMs); }

    public JSONObject exec(String[] argv, String cwd, Map<String, String> env, String stdin, long timeoutMs) throws IOException {
        Req r = req("exec").put2("argv", new JSONArray(java.util.Arrays.asList(argv))).put2("timeoutMs", timeoutMs);
        if (cwd != null) r.put2("cwd", cwd);
        if (env != null) r.put2("env", new JSONObject(env));
        if (stdin != null) r.put2("stdin", stdin);
        return checked(request(r.o));
    }

    /** Runs argv with stdin streamed from {@code in} (for example an archive to unpack). */
    public JSONObject execStream(String[] argv, InputStream in, long timeoutMs) throws IOException {
        LocalSocket s = open();
        try {
            OutputStream out = s.getOutputStream();
            JSONObject r = req("exec").put2("argv", new JSONArray(java.util.Arrays.asList(argv))).put2("timeoutMs", timeoutMs).put2("stream", true).o;
            out.write((r.toString() + "\n").getBytes(StandardCharsets.UTF_8));
            out.flush();
            BufferedInputStream bin = new BufferedInputStream(s.getInputStream());
            checked(parse(readLine(bin)));
            byte[] buf = new byte[64 << 10];
            int n;
            while ((n = in.read(buf)) > 0) out.write(buf, 0, n);
            out.flush();
            s.shutdownOutput();
            return checked(parse(readLine(bin)));
        } finally {
            close(s);
        }
    }

    /**
     * Starts a hosted task that keeps running after this app is gone. recovery "rearm" restarts it once after a
     * device restart (with SAR_TASK_RESUMED=1); key makes start idempotent: an in-flight task with the same key is
     * returned instead of a second one.
     */
    public JSONObject startTask(String name, String[] argv, String recovery, String key) throws IOException {
        Req r = req("task.start").put2("name", name).put2("argv", new JSONArray(java.util.Arrays.asList(argv)))
                .put2("recovery", recovery == null ? "none" : recovery);
        if (key != null) r.put2("key", key);
        return checked(request(r.o));
    }

    public JSONObject listTasks() throws IOException { return call("task.list"); }
    public JSONObject taskLogs(String taskId, int tail) throws IOException { return call("task.logs", "taskId", taskId, "tail", tail); }
    public JSONObject cancelTask(String taskId) throws IOException { return call("task.cancel", "taskId", taskId); }

    // ---- interactive sessions ----

    public JSONObject openSession(String name) throws IOException { return call("session.open", "name", name); }
    public JSONObject writeSession(String sessionId, String data) throws IOException { return call("session.write", "sessionId", sessionId, "data", data); }
    public JSONObject readSession(String sessionId, long since, long waitMs) throws IOException { return call("session.read", "sessionId", sessionId, "since", since, "waitMs", waitMs); }
    public JSONObject closeSession(String sessionId) throws IOException { return call("session.close", "sessionId", sessionId); }

    // ---- graphical session and browser ----

    public JSONObject startGui(String url) throws IOException { return url == null ? call("gui.start") : call("gui.start", "url", url); }
    public JSONObject guiStatus() throws IOException { return call("gui.status"); }
    public JSONObject guiWindows() throws IOException { return call("gui.windows"); }
    /** PNG of the session (base64 in pngB64). maxSide 0 = full size. */
    public JSONObject capture(int maxSide) throws IOException { return call("gui.capture", "maxSide", maxSide); }
    public JSONObject click(int x, int y) throws IOException { return call("gui.input", "action", "click", "x", x, "y", y); }
    public JSONObject drag(int x, int y, int toX, int toY) throws IOException { return call("gui.input", "action", "drag", "x", x, "y", y, "toX", toX, "toY", toY); }
    public JSONObject scroll(int x, int y, int dy) throws IOException { return call("gui.input", "action", "scroll", "x", x, "y", y, "dy", dy); }
    public JSONObject key(String keys) throws IOException { return call("gui.input", "action", "key", "keys", keys); }
    public JSONObject type(String text) throws IOException { return call("gui.input", "action", "type", "text", text); }
    public JSONObject openUrl(String url) throws IOException { return call("gui.open", "url", url); }
    public JSONObject stopGui() throws IOException { return call("gui.stop"); }

    // ---- reaching services inside the environment ----

    /** A raw byte stream to 127.0.0.1:port inside this Agent's environment. Close it when done. */
    public Stream connect(int port) throws IOException {
        LocalSocket s = open();
        try {
            s.getOutputStream().write((req("connect").put2("port", port).o.toString() + "\n").getBytes(StandardCharsets.UTF_8));
            BufferedInputStream in = new BufferedInputStream(s.getInputStream());
            checked(parse(readLine(in)));
            return new Stream(s, in);
        } catch (IOException e) {
            close(s);
            throw e;
        }
    }

    public interface Acceptor { void incoming(Stream stream); }

    /**
     * Listens on 127.0.0.1:port inside this Agent's environment and hands each connection to {@code acceptor}.
     * Blocks until the returned control stream is closed or the environment stops.
     */
    public void expose(int port, Acceptor acceptor) throws IOException {
        LocalSocket ctl = open();
        try {
            ctl.getOutputStream().write((req("expose").put2("port", port).o.toString() + "\n").getBytes(StandardCharsets.UTF_8));
            BufferedInputStream in = new BufferedInputStream(ctl.getInputStream());
            checked(parse(readLine(in)));
            while (true) {
                String line = readLine(in);
                if (line == null) break;
                JSONObject ev = parse(line);
                if (!"incoming".equals(ev.optString("event"))) continue;
                int conn = ev.optInt("conn");
                LocalSocket s = open();
                try {
                    s.getOutputStream().write((req("accept").put2("port", port).put2("conn", conn).o.toString() + "\n").getBytes(StandardCharsets.UTF_8));
                    BufferedInputStream sin = new BufferedInputStream(s.getInputStream());
                    checked(parse(readLine(sin)));
                    acceptor.incoming(new Stream(s, sin));
                } catch (IOException e) {
                    close(s);
                }
            }
        } finally {
            close(ctl);
        }
    }

    public static final class Stream implements Closeable {
        private final LocalSocket s;
        private final InputStream in;
        Stream(LocalSocket s, InputStream in) { this.s = s; this.in = in; }
        public InputStream input() { return in; }
        public OutputStream output() throws IOException { return s.getOutputStream(); }
        public void shutdownOutput() throws IOException { s.shutdownOutput(); }
        @Override public void close() { AgentRuntime.close(s); }
    }

    /** Low-level: send one contract request as-is (for tools and tests). The runtime still identifies the caller by UID. */
    public static JSONObject rawRequest(JSONObject req) throws IOException { return request(req); }

    // ---- plumbing ----

    private static final class Req {
        final JSONObject o = new JSONObject();
        Req put2(String k, Object v) { try { o.put(k, v); } catch (JSONException e) { throw new IllegalArgumentException(e); } return this; }
    }

    private Req req(String op) { return new Req().put2("id", 1).put2("op", op).put2("agent", agent); }

    private JSONObject call(String op, Object... kv) throws IOException {
        Req r = req(op);
        for (int i = 0; i + 1 < kv.length; i += 2) r.put2((String) kv[i], kv[i + 1]);
        return checked(request(r.o));
    }

    private static JSONObject obj(Object... kv) {
        Req r = new Req();
        for (int i = 0; i + 1 < kv.length; i += 2) r.put2((String) kv[i], kv[i + 1]);
        return r.o;
    }

    private static JSONObject checked(JSONObject res) throws RuntimeError {
        if (!res.optBoolean("ok")) throw new RuntimeError(res.optString("error", "failed"), res.optString("message"));
        return res;
    }

    private static LocalSocket open() throws IOException {
        LocalSocket s = new LocalSocket();
        try {
            s.connect(new LocalSocketAddress(SOCKET, LocalSocketAddress.Namespace.FILESYSTEM));
        } catch (IOException e) {
            close(s);
            throw new RuntimeError("unsupported", "System Agent Runtime is not present (" + e.getMessage() + ")");
        }
        return s;
    }

    private static JSONObject request(JSONObject req) throws IOException {
        LocalSocket s = open();
        try {
            OutputStream out = s.getOutputStream();
            out.write((req.toString() + "\n").getBytes(StandardCharsets.UTF_8));
            out.flush();
            String line = readLine(new BufferedInputStream(s.getInputStream()));
            if (line == null) throw new RuntimeError("unavailable", "runtime closed the connection");
            return parse(line);
        } finally {
            close(s);
        }
    }

    /** Reads one '\n'-terminated UTF-8 line byte by byte, so bytes after it stay in the stream. */
    private static String readLine(InputStream in) throws IOException {
        ByteArrayOutputStream b = new ByteArrayOutputStream();
        int c;
        while ((c = in.read()) >= 0) {
            if (c == '\n') return b.toString("UTF-8");
            b.write(c);
        }
        return b.size() > 0 ? b.toString("UTF-8") : null;
    }

    private static JSONObject parse(String line) throws IOException {
        if (line == null) throw new RuntimeError("unavailable", "runtime closed the connection");
        try { return new JSONObject(line); } catch (JSONException e) { throw new IOException(e); }
    }

    private static void close(LocalSocket s) { try { s.close(); } catch (IOException ignored) { } }
}
