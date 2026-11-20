package org.sar.probe;

import android.app.Activity;
import android.os.Bundle;
import android.util.Base64;
import android.util.Log;
import android.widget.TextView;

import org.json.JSONObject;
import org.sar.client.AgentRuntime;

import java.io.ByteArrayOutputStream;
import java.io.InputStream;
import java.nio.charset.StandardCharsets;

/**
 * Test driver. adb shell am start -n PKG/org.sar.probe.Probe --es rid ID --es b64 BASE64(JSON) [--es mode MODE]
 *   mode=raw (default): send the JSON request as-is through the SDK and log the reply.
 *   mode=bg:            the same, sent four seconds after this app has left the screen.
 *   mode=connect:       JSON {"agent":..,"port":..,"send":..}: open a contract stream and log what comes back.
 *   mode=expose:        JSON {"agent":..,"port":..,"reply":..}: serve "reply" on that port inside the environment.
 *   mode=crash:         kill this process (an app crash, not Force stop).
 * Results go to logcat as: SARPROBE: <rid> <json>
 */
public class Probe extends Activity {
    static final String TAG = "SARPROBE";

    @Override
    protected void onCreate(Bundle b) {
        super.onCreate(b);
        TextView t = new TextView(this);
        t.setText("SAR probe " + getPackageName());
        setContentView(t);
        handle(getIntent());
    }

    @Override
    protected void onNewIntent(android.content.Intent intent) {
        super.onNewIntent(intent);
        handle(intent);
    }

    private void handle(android.content.Intent intent) {
        String rid = intent.getStringExtra("rid");
        String mode = intent.getStringExtra("mode");
        String b64 = intent.getStringExtra("b64");
        if ("crash".equals(mode)) { android.os.Process.killProcess(android.os.Process.myPid()); return; }
        if (rid == null || b64 == null) return;
        String json = new String(Base64.decode(b64, Base64.DEFAULT), StandardCharsets.UTF_8);
        new Thread(() -> run(rid, mode == null ? "raw" : mode, json)).start();
        // Requests continue after the app has left the screen. The exceptions are the two that put a system dialog
        // on screen (asking for consent, asking to delete): the runtime shows those only for an app the person is
        // looking at, so the probe stays in front until the answer.
        boolean dialog = json.contains("\"consent.request\"") || json.contains("\"op\": \"delete\"");
        if (!dialog || "bg".equals(mode)) moveTaskToBack(true);
    }

    private void run(String rid, String mode, String json) {
        String out;
        try {
            JSONObject req = new JSONObject(json);
            switch (mode) {
                case "connect": {
                    AgentRuntime rt = new AgentRuntime(req.optString("agent", "default"));
                    try (AgentRuntime.Stream s = rt.connect(req.getInt("port"))) {
                        s.output().write(req.optString("send").getBytes(StandardCharsets.UTF_8));
                        s.output().flush();
                        s.shutdownOutput();
                        out = new JSONObject().put("ok", true).put("received", readAll(s.input())).toString();
                    }
                    break;
                }
                case "expose": {
                    AgentRuntime rt = new AgentRuntime(req.optString("agent", "default"));
                    String reply = req.optString("reply");
                    Log.i(TAG, rid + " {\"ok\":true,\"exposing\":" + req.getInt("port") + "}");
                    rt.expose(req.getInt("port"), stream -> new Thread(() -> {
                        try (AgentRuntime.Stream s = stream) {
                            s.output().write(reply.getBytes(StandardCharsets.UTF_8));
                            s.output().flush();
                        } catch (Exception ignored) { }
                    }).start());
                    out = "{\"ok\":true,\"exposeEnded\":true}";
                    break;
                }
                default: {
                    if ("bg".equals(mode)) Thread.sleep(4000);
                    JSONObject res = AgentRuntime.rawRequest(req);
                    String op = req.optString("op");
                    if ("consent.request".equals(op) || "delete".equals(op)) runOnUiThread(() -> moveTaskToBack(true));
                    if (res.has("pngB64")) {
                        // frames are too large for logcat: report a digest the test can compare
                        byte[] png = Base64.decode(res.getString("pngB64"), Base64.DEFAULT);
                        java.security.MessageDigest md = java.security.MessageDigest.getInstance("SHA-256");
                        StringBuilder hx = new StringBuilder();
                        for (byte x : md.digest(png)) hx.append(String.format("%02x", x));
                        res.remove("pngB64");
                        res.put("pngSha256", hx.toString()).put("pngBytes", png.length);
                    }
                    out = res.toString();
                }
            }
        } catch (Exception e) {
            out = "{\"ok\":false,\"exception\":" + JSONObject.quote(String.valueOf(e)) + "}";
        }
        // logcat lines are limited; split long replies
        int max = 3500;
        for (int i = 0, part = 0; i < out.length(); i += max, part++) {
            Log.i(TAG, rid + (out.length() > max ? "#" + part + " " : " ") + out.substring(i, Math.min(out.length(), i + max)));
        }
    }

    private static String readAll(InputStream in) throws java.io.IOException {
        ByteArrayOutputStream b = new ByteArrayOutputStream();
        byte[] buf = new byte[8192];
        int n;
        while ((n = in.read(buf)) > 0) b.write(buf, 0, n);
        return b.toString("UTF-8");
    }
}
