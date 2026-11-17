package org.sar.system;

import android.app.Activity;
import android.content.Intent;
import android.content.res.ColorStateList;
import android.os.Bundle;
import android.os.Handler;
import android.os.Looper;
import android.view.LayoutInflater;
import android.view.View;
import android.widget.ImageView;
import android.widget.LinearLayout;
import android.widget.TextView;

import org.json.JSONArray;
import org.json.JSONObject;

/**
 * Agent Runtime, the optional management view (FR-UX-04), reachable from Settings › Apps, the launcher and the
 * "Agents working" notification. Lists every Agent of this user; tapping one opens its page. Never a setup step.
 */
public class ManageActivity extends Activity {
    private final Handler main = new Handler(Looper.getMainLooper());
    private LinearLayout list;
    private final Runnable refresher = this::refresh;

    @Override
    protected void onCreate(Bundle b) {
        super.onCreate(b);
        setContentView(R.layout.activity_scaffold);
        Ui.edgeToEdge(this, findViewById(R.id.root));
        Ui.collapsingTitle(this, getString(R.string.app_name), !isTaskRoot());
        list = findViewById(R.id.list);
    }

    @Override protected void onResume() { super.onResume(); SarApp.listeners.add(refresher); refresh(); }
    @Override protected void onPause() { SarApp.listeners.remove(refresher); super.onPause(); }

    private void refresh() {
        new Thread(() -> {
            JSONObject res;
            try { res = Sard.op("sys.list", "user", android.os.Process.myUserHandle().hashCode()); }
            catch (Exception e) { main.post(() -> show(null, e.getMessage())); return; }
            main.post(() -> show(res, null));
        }).start();
    }

    private void show(JSONObject res, String err) {
        if (isDestroyed()) return;
        list.removeAllViews();
        if (res == null) {
            Ui.banner(list, R.drawable.ic_warning, getString(R.string.unavailable_title) + "\n" + err,
                    R.color.m3_error_container, R.color.m3_on_error_container);
            return;
        }
        TextView intro = (TextView) LayoutInflater.from(this).inflate(R.layout.item_section, list, false);
        intro.setTextAppearance(R.style.Text_BodyMedium);
        intro.setPadding(Ui.dp(this, 24), 0, Ui.dp(this, 24), Ui.dp(this, 8));
        intro.setText(R.string.list_intro);
        intro.setAccessibilityHeading(false);
        list.addView(intro);

        Ui.section(list, R.string.list_section);
        JSONArray agents = res.optJSONArray("agents");
        if (agents == null || agents.length() == 0) {
            Ui.row(list, R.drawable.ic_agent, getString(R.string.list_empty_title), getString(R.string.list_empty_body), null);
        } else {
            for (int i = 0; i < agents.length(); i++) agentRow(agents.optJSONObject(i));
        }

        Ui.section(list, R.string.list_about);
        JSONObject base = res.optJSONObject("base");
        boolean ok = base != null && base.optBoolean("available");
        Ui.row(list, R.drawable.ic_web, getString(R.string.about_browser),
                ok ? base.optString("browser") : getString(R.string.about_browser_missing), null);
        Ui.row(list, R.drawable.ic_info, getString(R.string.about_runtime), res.optString("version", "1.0"), null);
        if (ok) Ui.row(list, R.drawable.ic_terminal, getString(R.string.about_linux), linuxSummary(base.optString("release")), null);
    }

    /** "sar-base debian=13.7 node=v22.23.5 …" → "Debian 13.7 · Node.js 22.23.5". */
    static String linuxSummary(String release) {
        java.util.regex.Matcher deb = java.util.regex.Pattern.compile("debian=(\\S+)").matcher(release);
        java.util.regex.Matcher node = java.util.regex.Pattern.compile("node=v?(\\S+)").matcher(release);
        StringBuilder b = new StringBuilder();
        if (deb.find()) b.append("Debian ").append(deb.group(1));
        if (node.find()) b.append(b.length() > 0 ? " · " : "").append("Node.js ").append(node.group(1));
        return b.length() > 0 ? b.toString() : release;
    }

    private void agentRow(JSONObject a) {
        View v = LayoutInflater.from(this).inflate(R.layout.item_agent, list, false);
        String state = a.optString("state");
        ((ImageView) v.findViewById(R.id.icon)).setImageDrawable(Ui.appIcon(this, a.optString("pkg")));
        ((TextView) v.findViewById(R.id.title)).setText(a.optString("appLabel"));
        ((TextView) v.findViewById(R.id.summary)).setText(getString(R.string.item_summary, a.optString("agent"),
                Ui.stateLabel(this, state, a.optBoolean("retained"))));
        v.findViewById(R.id.dot).setBackgroundTintList(ColorStateList.valueOf(getColor(Ui.stateColor(state))));
        v.setOnClickListener(x -> startActivity(new Intent(this, AgentActivity.class).putExtra("agentId", a.optString("agentId"))));
        list.addView(v);
    }
}
