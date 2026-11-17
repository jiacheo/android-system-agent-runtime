package org.sar.probevpn;

import android.content.Intent;
import android.net.VpnService;
import android.os.ParcelFileDescriptor;
import android.util.Log;

import java.io.FileInputStream;
import java.io.FileOutputStream;
import java.nio.charset.StandardCharsets;

/**
 * Test VPN for A-VPN. Tunnel address 100.64.100.1/24, DNS server 100.64.100.53 (inside the tunnel). Extras:
 * routes (comma-separated CIDRs, default 0.0.0.0/0), allow (comma-separated packages; default: every app),
 * stop (true to tear the VPN down). DNS: intranet.corp resolves to 203.0.113.10; every other name is REFUSED, so a
 * resolver moves on to its next server. Every packet that enters the tunnel is logged as
 * "pkt <proto> <src> -> <dst>:<port>"; nothing is forwarded.
 */
public class TestVpn extends VpnService {
    static final String TAG = "SARVPN";
    static final String DNS = "100.64.100.53";
    private ParcelFileDescriptor tun;
    private Thread reader;

    @Override
    public int onStartCommand(Intent i, int flags, int startId) {
        stopTunnel();
        if (i != null && i.getBooleanExtra("stop", false)) {
            Log.i(TAG, "stopped");
            stopSelf();
            return START_NOT_STICKY;
        }
        String routes = i != null && i.getStringExtra("routes") != null ? i.getStringExtra("routes") : "0.0.0.0/0";
        String allow = i != null ? i.getStringExtra("allow") : null;
        try {
            // blocking: establish() returns a non-blocking descriptor by default, and an empty read would end the loop
            Builder b = new Builder().setSession("SAR test VPN").setMtu(1500).setBlocking(true)
                    .addAddress("100.64.100.1", 24).addDnsServer(DNS);
            for (String r : routes.split(",")) {
                String[] p = r.trim().split("/");
                b.addRoute(p[0], Integer.parseInt(p[1]));
            }
            if (allow != null && !allow.isEmpty())
                for (String pkg : allow.split(",")) b.addAllowedApplication(pkg.trim());
            tun = b.establish();
            Log.i(TAG, "up routes=" + routes + " allow=" + (allow == null ? "all" : allow));
        } catch (Exception e) {
            Log.e(TAG, "establish: " + e);
            return START_NOT_STICKY;
        }
        ParcelFileDescriptor fd = tun;
        reader = new Thread(() -> loop(fd), "sar-test-vpn");
        reader.start();
        return START_STICKY;
    }

    private void loop(ParcelFileDescriptor fd) {
        byte[] buf = new byte[32768];
        try (FileInputStream in = new FileInputStream(fd.getFileDescriptor());
             FileOutputStream out = new FileOutputStream(fd.getFileDescriptor())) {
            while (true) {
                int n = in.read(buf);
                if (n < 0) break;
                if (n == 0) continue;
                if ((buf[0] >> 4) != 4 || n < 20) continue;
                int ihl = (buf[0] & 15) * 4, proto = buf[9] & 255;
                String src = ip(buf, 12), dst = ip(buf, 16);
                int dport = (proto == 6 || proto == 17) && n >= ihl + 4 ? ((buf[ihl + 2] & 255) << 8) | (buf[ihl + 3] & 255) : 0;
                Log.i(TAG, "pkt " + (proto == 6 ? "tcp" : proto == 17 ? "udp" : "p" + proto) + " " + src + " -> " + dst + ":" + dport);
                if (proto == 17 && dport == 53 && DNS.equals(dst)) {
                    byte[] reply = dns(buf, ihl, n);
                    if (reply != null) out.write(reply);
                }
            }
        } catch (Exception e) {
            Log.i(TAG, "reader: " + e.getMessage());
        }
    }

    /** Answers one DNS query: A 203.0.113.10 for intranet.corp, REFUSED for anything else. */
    private static byte[] dns(byte[] p, int ihl, int n) {
        int q = ihl + 8;
        if (n < q + 12) return null;
        StringBuilder name = new StringBuilder();
        int i = q + 12;
        while (i < n && p[i] != 0) {
            int len = p[i] & 255;
            if (name.length() > 0) name.append('.');
            name.append(new String(p, i + 1, Math.min(len, n - i - 1), StandardCharsets.US_ASCII));
            i += len + 1;
        }
        int qEnd = i + 5; // zero byte, QTYPE, QCLASS
        if (qEnd > n) return null;
        int qtype = ((p[i + 1] & 255) << 8) | (p[i + 2] & 255);
        boolean hit = "intranet.corp".equalsIgnoreCase(name.toString()) && qtype == 1;
        Log.i(TAG, "dns " + name + " type " + qtype + " -> " + (hit ? "203.0.113.10" : "REFUSED"));
        int qdLen = qEnd - q;
        byte[] answer = hit ? new byte[]{(byte) 0xc0, 0x0c, 0, 1, 0, 1, 0, 0, 0, 60, 0, 4, (byte) 203, 0, 113, 10} : new byte[0];
        int udpLen = 8 + qdLen + answer.length, total = 20 + udpLen;
        byte[] r = new byte[total];
        r[0] = 0x45; r[2] = (byte) (total >> 8); r[3] = (byte) total; r[8] = 64; r[9] = 17;
        System.arraycopy(p, 16, r, 12, 4); // src = the DNS server (the query's destination)
        System.arraycopy(p, 12, r, 16, 4); // dst = the asker
        int sum = 0;
        for (int k = 0; k < 20; k += 2) sum += ((r[k] & 255) << 8) | (r[k + 1] & 255);
        while ((sum >> 16) != 0) sum = (sum & 0xffff) + (sum >> 16);
        sum = ~sum & 0xffff;
        r[10] = (byte) (sum >> 8); r[11] = (byte) sum;
        r[20] = p[ihl + 2]; r[21] = p[ihl + 3]; r[22] = p[ihl]; r[23] = p[ihl + 1]; // ports swapped
        r[24] = (byte) (udpLen >> 8); r[25] = (byte) udpLen; // UDP checksum 0: allowed for IPv4
        System.arraycopy(p, q, r, 28, qdLen);
        r[30] = (byte) 0x81; r[31] = (byte) (hit ? 0x80 : 0x85); // response, RD+RA; rcode 0 or 5 (REFUSED)
        r[34] = 0; r[35] = (byte) (hit ? 1 : 0); r[36] = 0; r[37] = 0; r[38] = 0; r[39] = 0; // ANCOUNT, NS, AR
        System.arraycopy(answer, 0, r, 28 + qdLen, answer.length);
        return r;
    }

    private static String ip(byte[] b, int o) {
        return (b[o] & 255) + "." + (b[o + 1] & 255) + "." + (b[o + 2] & 255) + "." + (b[o + 3] & 255);
    }

    private void stopTunnel() {
        if (tun != null) {
            try { tun.close(); } catch (Exception ignored) { }
            tun = null;
        }
    }

    @Override
    public void onRevoke() { stopTunnel(); super.onRevoke(); }

    @Override
    public void onDestroy() { stopTunnel(); super.onDestroy(); }
}
