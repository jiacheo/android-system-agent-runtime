package org.sar.system;

import android.net.LocalSocket;
import android.net.LocalSocketAddress;

import org.json.JSONObject;

import java.io.BufferedReader;
import java.io.IOException;
import java.io.InputStreamReader;
import java.io.OutputStream;
import java.nio.charset.StandardCharsets;

/** Minimal request/response client for sard's /dev/socket/sard (one connection per call). */
final class Sard {
    static final String SOCKET = "/dev/socket/sard";

    static JSONObject call(JSONObject req) throws IOException {
        LocalSocket s = new LocalSocket();
        try {
            s.connect(new LocalSocketAddress(SOCKET, LocalSocketAddress.Namespace.FILESYSTEM));
            s.setSoTimeout(60_000);
            OutputStream out = s.getOutputStream();
            out.write((req.toString() + "\n").getBytes(StandardCharsets.UTF_8));
            out.flush();
            BufferedReader r = new BufferedReader(new InputStreamReader(s.getInputStream(), StandardCharsets.UTF_8), 1 << 16);
            String line = r.readLine();
            if (line == null) throw new IOException("sard closed the connection");
            return new JSONObject(line);
        } catch (org.json.JSONException e) {
            throw new IOException(e);
        } finally {
            try { s.close(); } catch (IOException ignored) { }
        }
    }

    static JSONObject op(String op, Object... kv) throws IOException {
        try {
            JSONObject req = new JSONObject().put("id", 1).put("op", op);
            for (int i = 0; i + 1 < kv.length; i += 2) req.put((String) kv[i], kv[i + 1]);
            JSONObject res = call(req);
            if (!res.optBoolean("ok")) throw new IOException(res.optString("error") + ": " + res.optString("message"));
            return res;
        } catch (org.json.JSONException e) {
            throw new IOException(e);
        }
    }
}
