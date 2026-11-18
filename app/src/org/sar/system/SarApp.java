package org.sar.system;

import android.app.Application;
import android.app.Notification;
import android.app.NotificationChannel;
import android.app.NotificationManager;
import android.app.PendingIntent;
import android.content.BroadcastReceiver;
import android.content.Context;
import android.content.Intent;
import android.content.IntentFilter;
import android.content.pm.ApplicationInfo;
import android.content.pm.PackageInfo;
import android.content.pm.PackageManager;
import android.content.pm.Signature;
import android.net.LocalSocket;
import android.net.LocalSocketAddress;
import android.os.Handler;
import android.os.Looper;
import android.os.UserHandle;
import android.util.Log;

import org.json.JSONObject;

import java.io.BufferedReader;
import java.io.InputStreamReader;
import java.io.OutputStream;
import java.nio.charset.StandardCharsets;
import java.security.MessageDigest;
import java.util.ArrayList;
import java.util.Collections;
import java.util.List;
import java.util.concurrent.CopyOnWriteArrayList;

/**
 * Persistent system process. Keeps the system channel to sard open: answers "who is this UID" (package,
 * signing certificate, compatibility, INTERNET), shows the consent and delete prompts sard asks for, relays
 * Force stop and uninstall broadcasts, and keeps the "Agents working" notification current.
 */
public class SarApp extends Application {
    static final String TAG = "SarSystem";
    static final String PERM = "org.sar.permission.USE_AGENT_RUNTIME";
    static final String CHANNEL = "sar_activity";
    static final int NOTIF_ID = 7801;

    static final List<Runnable> listeners = new CopyOnWriteArrayList<>();
    private final Handler main = new Handler(Looper.getMainLooper());
    private volatile OutputStream channelOut;

    @Override
    public void onCreate() {
        super.onCreate();
        NotificationManager nm = getSystemService(NotificationManager.class);
        NotificationChannel ch = new NotificationChannel(CHANNEL, getString(R.string.notif_channel), NotificationManager.IMPORTANCE_LOW);
        ch.setShowBadge(false);
        ch.setDescription(getString(R.string.notif_channel_desc));
        nm.createNotificationChannel(ch);

        IntentFilter f = new IntentFilter();
        f.addAction(Intent.ACTION_PACKAGE_RESTARTED);
        f.addAction(Intent.ACTION_PACKAGE_FULLY_REMOVED);
        f.addDataScheme("package");
        registerReceiver(new BroadcastReceiver() {
            @Override public void onReceive(Context c, Intent i) {
                String pkg = i.getData() == null ? null : i.getData().getSchemeSpecificPart();
                int uid = i.getIntExtra(Intent.EXTRA_UID, -1);
                if (pkg == null || uid < 0) return;
                String evt = Intent.ACTION_PACKAGE_RESTARTED.equals(i.getAction()) ? "force-stop" : "removed";
                new Thread(() -> {
                    try { Sard.op("sys.pkg", "event", evt, "pkg", pkg, "uid", uid); }
                    catch (Exception e) { Log.w(TAG, "relay " + evt + " " + pkg + ": " + e); }
                }).start();
            }
        }, f, Context.RECEIVER_EXPORTED);

        new Thread(this::channelLoop, "sar-channel").start();
        watchNetworks();
    }

    private final Runnable netChanged = () -> new Thread(() -> {
        try { Sard.op("sys.netchanged"); } catch (Exception e) { Log.i(TAG, "netchanged: " + e.getMessage()); }
    }).start();

    /**
     * Tells sard when a network appears, goes or changes (Wi-Fi, cellular, a VPN), so Agents follow their apps'
     * networks at once instead of at the next periodic refresh. Bursts are coalesced (500 ms).
     */
    private void watchNetworks() {
        android.net.NetworkRequest any = new android.net.NetworkRequest.Builder()
                .removeCapability(android.net.NetworkCapabilities.NET_CAPABILITY_NOT_VPN)
                .removeCapability(android.net.NetworkCapabilities.NET_CAPABILITY_NOT_RESTRICTED)
                .removeCapability(android.net.NetworkCapabilities.NET_CAPABILITY_TRUSTED)
                .build();
        android.net.ConnectivityManager.NetworkCallback cb = new android.net.ConnectivityManager.NetworkCallback() {
            private void changed() {
                main.removeCallbacks(netChanged);
                main.postDelayed(netChanged, 500);
            }
            @Override public void onAvailable(android.net.Network n) { changed(); }
            @Override public void onLost(android.net.Network n) { changed(); }
            @Override public void onLinkPropertiesChanged(android.net.Network n, android.net.LinkProperties lp) { changed(); }
        };
        try {
            getSystemService(android.net.ConnectivityManager.class).registerNetworkCallback(any, cb);
        } catch (Exception e) {
            Log.w(TAG, "network callback: " + e);
        }
    }

    static void changed() { for (Runnable r : listeners) r.run(); }

    private void channelLoop() {
        while (true) {
            LocalSocket s = new LocalSocket();
            try {
                s.connect(new LocalSocketAddress(Sard.SOCKET, LocalSocketAddress.Namespace.FILESYSTEM));
                OutputStream out = s.getOutputStream();
                out.write("{\"id\":1,\"op\":\"sys.attach\"}\n".getBytes(StandardCharsets.UTF_8));
                out.flush();
                channelOut = out;
                BufferedReader r = new BufferedReader(new InputStreamReader(s.getInputStream(), StandardCharsets.UTF_8));
                String line;
                while ((line = r.readLine()) != null) {
                    JSONObject m = new JSONObject(line);
                    if ("dns".equals(m.optString("req"))) answerDns(m);
                    else if (m.has("req")) answer(m);
                    else if (m.has("evt")) event(m);
                }
            } catch (Exception e) {
                Log.i(TAG, "system channel: " + e.getMessage());
            } finally {
                channelOut = null;
                try { s.close(); } catch (Exception ignored) { }
            }
            try { Thread.sleep(1500); } catch (InterruptedException ignored) { }
        }
    }

    private synchronized void reply(JSONObject m) {
        OutputStream out = channelOut;
        if (out == null) return;
        try {
            out.write((m.toString() + "\n").getBytes(StandardCharsets.UTF_8));
            out.flush();
        } catch (Exception e) { Log.w(TAG, "reply: " + e); }
    }

    /** "resolve": identity facts the daemon cannot read itself. */
    /**
     * "dns": the IPv4 DNS servers of every network, by interface name (wlan0, rmnet_data0, tun0, ...). sard routes
     * each environment like its app and gives it the resolvers of the networks on that route (a VPN's first). The
     * framework is the only reliable source: sard itself cannot read ConnectivityService.
     */
    private void answerDns(JSONObject m) {
        JSONObject res = new JSONObject();
        try {
            res.put("rid", m.optInt("rid"));
            JSONObject links = new JSONObject();
            android.net.ConnectivityManager cm = getSystemService(android.net.ConnectivityManager.class);
            for (android.net.Network n : cm.getAllNetworks()) {
                android.net.LinkProperties lp = cm.getLinkProperties(n);
                if (lp == null || lp.getInterfaceName() == null) continue;
                org.json.JSONArray list = new org.json.JSONArray();
                for (java.net.InetAddress a : lp.getDnsServers())
                    if (a instanceof java.net.Inet4Address) list.put(a.getHostAddress());
                links.put(lp.getInterfaceName(), list);
            }
            res.put("links", links);
        } catch (Exception e) {
            try { res.put("error", String.valueOf(e)); } catch (Exception ignored) { }
        }
        reply(res);
    }

    private void answer(JSONObject m) {
        JSONObject res = new JSONObject();
        try {
            res.put("rid", m.optInt("rid"));
            int uid = m.optInt("uid", -1);
            PackageManager pm = getPackageManager();
            String[] pkgs = pm.getPackagesForUid(uid);
            if (pkgs == null || pkgs.length != 1) {
                res.put("error", "uid " + uid + " is not exactly one package");
            } else {
                String pkg = pkgs[0];
                int user = uid / 100000;
                PackageInfo pi = packageInfoAsUser(pm, pkg, user);
                List<String> digests = new ArrayList<>();
                Signature[] sigs = pi.signingInfo.hasMultipleSigners()
                        ? pi.signingInfo.getApkContentsSigners() : pi.signingInfo.getSigningCertificateHistory();
                if (!pi.signingInfo.hasMultipleSigners() && sigs.length > 0) sigs = new Signature[]{sigs[sigs.length - 1]};
                for (Signature s : sigs) digests.add(hex(MessageDigest.getInstance("SHA-256").digest(s.toByteArray())));
                Collections.sort(digests);
                ApplicationInfo ai = pi.applicationInfo;
                res.put("pkg", pkg)
                   .put("cert", String.join(":", digests))
                   .put("label", String.valueOf(pm.getApplicationLabel(ai)))
                   .put("compatible", pm.checkPermission(PERM, pkg) == PackageManager.PERMISSION_GRANTED)
                   .put("internet", pm.checkPermission(android.Manifest.permission.INTERNET, pkg) == PackageManager.PERMISSION_GRANTED);
            }
        } catch (Exception e) {
            try { res.put("error", String.valueOf(e)); } catch (Exception ignored) { }
        }
        reply(res);
    }

    private void event(JSONObject m) {
        String evt = m.optString("evt");
        switch (evt) {
            case "consent": {
                Intent i = new Intent(this, ConsentActivity.class)
                        .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK | Intent.FLAG_ACTIVITY_MULTIPLE_TASK)
                        .putExtra("agentId", m.optString("agentId"))
                        .putExtra("pkg", m.optString("pkg"))
                        .putExtra("appLabel", m.optString("appLabel"))
                        .putExtra("agent", m.optString("agent"))
                        .putExtra("restoreOffer", m.optBoolean("restoreOffer"));
                startAsUser(i, m.optInt("user"));
                break;
            }
            case "confirm-delete": {
                Intent i = new Intent(this, DeleteActivity.class)
                        .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK | Intent.FLAG_ACTIVITY_MULTIPLE_TASK)
                        .putExtra("agentId", m.optString("agentId"))
                        .putExtra("appLabel", m.optString("appLabel"))
                        .putExtra("agent", m.optString("agent"));
                startActivity(i);
                break;
            }
            case "activity":
                main.post(() -> notifyActivity(m.optInt("running")));
                main.post(SarApp::changed);
                break;
            default:
                main.post(SarApp::changed);
        }
    }

    /** System-owned, glanceable indicator (FR-UX-06). Dismissing it never stops work. */
    private void notifyActivity(int running) {
        NotificationManager nm = getSystemService(NotificationManager.class);
        if (running <= 0) { nm.cancel(NOTIF_ID); return; }
        new Thread(() -> {
            String title = getResources().getQuantityString(R.plurals.notif_title_many, running, running);
            if (running == 1) {
                try {
                    org.json.JSONArray as = Sard.op("sys.list", "user", android.os.Process.myUserHandle().hashCode()).optJSONArray("agents");
                    for (int i = 0; as != null && i < as.length(); i++) {
                        String st = as.optJSONObject(i).optString("state");
                        if ("running".equals(st) || "user-controlled".equals(st) || "resource-limited".equals(st)) {
                            title = getString(R.string.notif_title_one, as.optJSONObject(i).optString("appLabel"));
                            break;
                        }
                    }
                } catch (Exception ignored) { }
            }
            PendingIntent pi = PendingIntent.getActivity(this, 0, new Intent(this, ManageActivity.class),
                    PendingIntent.FLAG_IMMUTABLE | PendingIntent.FLAG_UPDATE_CURRENT);
            Notification n = new Notification.Builder(this, CHANNEL)
                    .setSmallIcon(R.drawable.ic_stat_agent)
                    .setColor(getColor(R.color.m3_primary))
                    .setContentTitle(title)
                    .setContentText(getString(R.string.notif_text))
                    .setStyle(new Notification.BigTextStyle().bigText(getString(R.string.notif_text)))
                    .setContentIntent(pi)
                    .addAction(new Notification.Action.Builder(null, getString(R.string.notif_manage), pi).build())
                    .setCategory(Notification.CATEGORY_STATUS)
                    .setShowWhen(false)
                    .setOnlyAlertOnce(true)
                    .build();
            nm.notify(NOTIF_ID, n);
        }).start();
    }

    // Hidden platform APIs (this app is platform-signed); fall back to the current user.
    private static PackageInfo packageInfoAsUser(PackageManager pm, String pkg, int user) throws Exception {
        try {
            return (PackageInfo) PackageManager.class.getMethod("getPackageInfoAsUser", String.class, int.class, int.class)
                    .invoke(pm, pkg, PackageManager.GET_SIGNING_CERTIFICATES, user);
        } catch (Exception e) {
            // Not the system UID (root-module install: a privileged app): the hidden call is unavailable or refused.
            // The current user's view is what this app can see; the package's certificate is the same in every user.
            return pm.getPackageInfo(pkg, PackageManager.GET_SIGNING_CERTIFICATES);
        }
    }

    private void startAsUser(Intent i, int user) {
        try {
            Context.class.getMethod("startActivityAsUser", Intent.class, UserHandle.class).invoke(this, i, UserHandle.getUserHandleForUid(user * 100000));
        } catch (Exception e) {
            startActivity(i);
        }
    }

    static String hex(byte[] b) {
        StringBuilder sb = new StringBuilder();
        for (byte x : b) sb.append(String.format("%02x", x));
        return sb.toString();
    }
}
