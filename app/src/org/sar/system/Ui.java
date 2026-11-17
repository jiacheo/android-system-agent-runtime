package org.sar.system;

import android.app.Activity;
import android.content.Context;
import android.content.pm.PackageManager;
import android.content.res.ColorStateList;
import android.graphics.Insets;
import android.graphics.drawable.Drawable;
import android.text.format.Formatter;
import android.view.LayoutInflater;
import android.view.View;
import android.view.ViewGroup;
import android.view.WindowInsets;
import android.widget.ImageView;
import android.widget.ScrollView;
import android.widget.TextView;

/** Shared Material 3 helpers for the system screens: edge-to-edge insets, the collapsing top bar, list rows, states. */
final class Ui {
    private Ui() { }

    /** Draw behind the system bars and pad the root by the bars, cutout and keyboard (edge-to-edge). */
    static void edgeToEdge(Activity a, View root) {
        a.getWindow().setDecorFitsSystemWindows(false);
        root.setOnApplyWindowInsetsListener((v, insets) -> {
            Insets i = insets.getInsets(WindowInsets.Type.systemBars() | WindowInsets.Type.displayCutout() | WindowInsets.Type.ime());
            v.setPadding(i.left, i.top, i.right, i.bottom);
            return WindowInsets.CONSUMED;
        });
    }

    /** Large title in the content; the small bar title fades in and the bar tints once it has scrolled away. */
    static void collapsingTitle(Activity a, CharSequence title, boolean showUp) {
        TextView large = a.findViewById(R.id.large_title);
        TextView small = a.findViewById(R.id.bar_title);
        View bar = a.findViewById(R.id.top_bar);
        View nav = a.findViewById(R.id.nav);
        ScrollView scroll = a.findViewById(R.id.scroll);
        large.setText(title);
        small.setText(title);
        nav.setVisibility(showUp ? View.VISIBLE : View.GONE);
        nav.setOnClickListener(v -> a.onBackPressed());
        if (!showUp) ((ViewGroup.MarginLayoutParams) small.getLayoutParams()).setMarginStart(dp(a, 16));
        int surface = a.getColor(R.color.m3_surface), container = a.getColor(R.color.m3_surface_container);
        scroll.setOnScrollChangeListener((v, x, y, ox, oy) -> {
            float t = Math.max(0f, Math.min(1f, (y - large.getHeight() / 2f) / (large.getHeight() / 2f + 1)));
            small.setAlpha(t);
            bar.setBackgroundColor(y > 0 ? container : surface);
        });
    }

    static View section(ViewGroup parent, int text) {
        TextView t = (TextView) LayoutInflater.from(parent.getContext()).inflate(R.layout.item_section, parent, false);
        t.setText(text);
        parent.addView(t);
        return t;
    }

    static View row(ViewGroup parent, int icon, CharSequence title, CharSequence summary, View.OnClickListener click) {
        View v = LayoutInflater.from(parent.getContext()).inflate(R.layout.item_row, parent, false);
        ImageView iv = v.findViewById(R.id.icon);
        if (icon != 0) iv.setImageResource(icon); else iv.setVisibility(View.INVISIBLE);
        ((TextView) v.findViewById(R.id.title)).setText(title);
        TextView s = v.findViewById(R.id.summary);
        if (summary == null || summary.length() == 0) s.setVisibility(View.GONE); else s.setText(summary);
        if (click != null) v.setOnClickListener(click); else { v.setBackground(null); v.setClickable(false); }
        parent.addView(v);
        return v;
    }

    static View banner(ViewGroup parent, int icon, CharSequence text, int bg, int fg) {
        View v = LayoutInflater.from(parent.getContext()).inflate(R.layout.item_banner, parent, false);
        tintBanner(v, icon, text, bg, fg);
        parent.addView(v);
        return v;
    }

    static void tintBanner(View v, int icon, CharSequence text, int bg, int fg) {
        Context c = v.getContext();
        v.setBackgroundTintList(ColorStateList.valueOf(c.getColor(bg)));
        ImageView iv = v.findViewById(R.id.icon);
        iv.setImageResource(icon);
        iv.setImageTintList(ColorStateList.valueOf(c.getColor(fg)));
        TextView t = v.findViewById(R.id.text);
        t.setText(text);
        t.setTextColor(c.getColor(fg));
    }

    static Drawable appIcon(Context c, String pkg) {
        try { return c.getPackageManager().getApplicationIcon(pkg); }
        catch (PackageManager.NameNotFoundException e) { return c.getDrawable(R.mipmap.ic_launcher); }
    }

    static String bytes(Context c, long n) { return Formatter.formatShortFileSize(c, n); }

    static int stateText(String s) {
        switch (s) {
            case "running": return R.string.state_running;
            case "ready": return R.string.state_ready;
            case "paused": return R.string.state_paused;
            case "user-controlled": return R.string.state_user_controlled;
            case "resource-limited": return R.string.state_limited;
            case "interrupted": return R.string.state_interrupted;
            case "unavailable": return R.string.state_unavailable;
            case "revoked": return R.string.state_revoked;
            case "denied": return R.string.state_denied;
            case "consent-pending": return R.string.state_pending;
            case "uninstalled": return R.string.state_uninstalled;
            default: return 0;
        }
    }

    static CharSequence stateLabel(Context c, String s, boolean retained) {
        if (retained) return c.getString(R.string.state_retained);
        int r = stateText(s);
        return r == 0 ? s : c.getString(r);
    }

    /** Status dot color: working = primary, needs attention = error, paused/idle = outline. */
    static int stateColor(String s) {
        switch (s) {
            case "running": case "user-controlled": return R.color.m3_primary;
            case "interrupted": case "resource-limited": case "consent-pending": return R.color.m3_error;
            default: return R.color.m3_outline;
        }
    }

    static int dp(Context c, int v) { return Math.round(v * c.getResources().getDisplayMetrics().density); }
}
