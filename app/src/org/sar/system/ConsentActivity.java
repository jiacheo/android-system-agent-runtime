package org.sar.system;

import android.app.Activity;
import android.content.pm.ApplicationInfo;
import android.content.pm.PackageManager;
import android.content.res.Configuration;
import android.graphics.drawable.Drawable;
import android.os.Bundle;
import android.text.Html;
import android.text.TextUtils;
import android.util.Log;
import android.view.LayoutInflater;
import android.view.View;
import android.widget.CheckBox;
import android.widget.ImageView;
import android.widget.LinearLayout;
import android.widget.TextView;
import android.window.OnBackInvokedDispatcher;

/**
 * The one system-owned Allow / Don't allow prompt (FR-AUTH-01/05/06, FR-UX-05), laid out like the platform
 * runtime-permission dialog. Names the app and the Agent, discloses background, visual-work and resource use,
 * hides non-system overlays and ignores obscured touches so an app cannot dress it up or click it for the user.
 * Leaving without choosing (Back, Home, recents) counts as Don't allow: nothing is allocated.
 */
public class ConsentActivity extends Activity {
    /**
     * The prompt open for each Agent. A repeated request replaces it with a fresh prompt on top (the earlier one may
     * be behind the app that asked again, or left in the background by Home) instead of stacking a second one or
     * showing nothing.
     */
    static final java.util.Map<String, ConsentActivity> open = new java.util.concurrent.ConcurrentHashMap<>();
    private boolean decided;
    private String agentId;

    @Override
    protected void onCreate(Bundle b) {
        super.onCreate(b);
        getWindow().setHideOverlayWindows(true);
        setFinishOnTouchOutside(false);
        agentId = getIntent().getStringExtra("agentId");
        if (agentId == null) { decided = true; finish(); return; }
        ConsentActivity earlier = open.put(agentId, this);
        if (earlier != null && earlier != this) earlier.closeUnanswered();
        String pkg = getIntent().getStringExtra("pkg");
        String label = getIntent().getStringExtra("appLabel");
        String agent = getIntent().getStringExtra("agent");
        boolean restoreOffer = getIntent().getBooleanExtra("restoreOffer", false);
        boolean net = false;
        Drawable icon = null;
        try {
            PackageManager pm = getPackageManager();
            ApplicationInfo ai = pm.getApplicationInfo(pkg, 0);
            icon = pm.getApplicationIcon(ai);
            net = pm.checkPermission(android.Manifest.permission.INTERNET, pkg) == PackageManager.PERMISSION_GRANTED;
        } catch (Exception ignored) { }

        setContentView(R.layout.dialog_consent);
        DeleteActivity.fitWidth(this, getWindow());
        if (icon != null) ((ImageView) findViewById(R.id.app_icon)).setImageDrawable(icon);
        else ((ImageView) findViewById(R.id.app_icon)).setImageResource(R.mipmap.ic_launcher);
        TextView title = findViewById(R.id.title);
        title.setText(Html.fromHtml(getString(R.string.consent_title, TextUtils.htmlEncode(label)), Html.FROM_HTML_MODE_LEGACY));
        ((TextView) findViewById(R.id.subtitle)).setText(getString(R.string.consent_subtitle, agent) + "\n" + pkg);

        LinearLayout facts = findViewById(R.id.facts);
        fact(facts, R.drawable.ic_terminal, R.string.consent_cmd);
        fact(facts, R.drawable.ic_schedule, R.string.consent_bg);
        fact(facts, R.drawable.ic_web, R.string.consent_gui);
        fact(facts, R.drawable.ic_lock, R.string.consent_private);
        fact(facts, R.drawable.ic_battery, net ? R.string.consent_res_net : R.string.consent_res);

        CheckBox restore = findViewById(R.id.restore);
        restore.setVisibility(restoreOffer ? View.VISIBLE : View.GONE);
        findViewById(R.id.deny).setOnClickListener(v -> decide(false, false));
        findViewById(R.id.allow).setOnClickListener(v -> decide(true, restoreOffer && restore.isChecked()));
        getOnBackInvokedDispatcher().registerOnBackInvokedCallback(OnBackInvokedDispatcher.PRIORITY_DEFAULT, () -> decide(false, false));
    }

    private void fact(LinearLayout parent, int icon, int text) {
        View v = LayoutInflater.from(this).inflate(R.layout.item_fact, parent, false);
        ((ImageView) v.findViewById(R.id.icon)).setImageResource(icon);
        ((TextView) v.findViewById(R.id.text)).setText(text);
        parent.addView(v);
    }

    @Override
    public void onConfigurationChanged(Configuration c) {
        super.onConfigurationChanged(c);
        DeleteActivity.fitWidth(this, getWindow()); // rotation keeps the prompt (and the pending answer), resized
    }

    private void decide(boolean allow, boolean restore) {
        if (decided) return;
        decided = true;
        new Thread(() -> {
            try { Sard.op("sys.decide", "agentId", agentId, "allow", allow, "restore", restore); }
            catch (Exception e) { Log.w(SarApp.TAG, "decide: " + e); }
        }).start();
        finish();
    }

    /** Closes this prompt without an answer: a newer prompt for the same Agent takes its place. */
    private void closeUnanswered() {
        decided = true;
        finish();
    }

    @Override
    protected void onDestroy() {
        if (!decided && isFinishing()) decide(false, false);
        if (agentId != null) open.remove(agentId, this); // however this prompt ends, the Agent may be asked about again
        super.onDestroy();
    }
}
