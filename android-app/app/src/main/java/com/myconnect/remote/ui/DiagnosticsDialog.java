package com.myconnect.remote.ui;

import android.app.Activity;
import android.app.AlertDialog;
import android.content.ClipData;
import android.content.ClipboardManager;
import android.content.Context;
import android.graphics.Color;
import android.graphics.Typeface;
import android.graphics.drawable.GradientDrawable;
import android.os.Build;
import android.text.TextUtils;
import android.view.Gravity;
import android.view.View;
import android.view.ViewGroup;
import android.widget.Button;
import android.widget.LinearLayout;
import android.widget.ScrollView;
import android.widget.TextView;
import android.widget.Toast;

import com.myconnect.remote.core.ApiClient;
import com.myconnect.remote.core.DebugLog;

public final class DiagnosticsDialog {

    private DiagnosticsDialog() {}

    public static void show(Activity activity, Runnable onTestNow) {
        int pad = dp(activity, 16);

        LinearLayout root = new LinearLayout(activity);
        root.setOrientation(LinearLayout.VERTICAL);
        root.setBackgroundColor(Color.parseColor("#0B1120"));
        root.setPadding(pad, pad, pad, pad);

        // Header
        TextView title = new TextView(activity);
        title.setText("Diagnostics & Debug Log");
        title.setTextColor(Color.WHITE);
        title.setTextSize(18);
        title.setTypeface(Typeface.DEFAULT_BOLD);
        root.addView(title);

        TextView deviceInfo = new TextView(activity);
        deviceInfo.setText(buildDeviceSummary(activity));
        deviceInfo.setTextColor(Color.parseColor("#94A3B8"));
        deviceInfo.setTextSize(12);
        deviceInfo.setPadding(0, dp(activity, 6), 0, dp(activity, 12));
        root.addView(deviceInfo);

        // Log area
        ScrollView scroll = new ScrollView(activity);
        GradientDrawable logBg = new GradientDrawable();
        logBg.setColor(Color.parseColor("#060A12"));
        logBg.setCornerRadius(dp(activity, 10));
        logBg.setStroke(dp(activity, 1), Color.parseColor("#1E293B"));
        scroll.setBackground(logBg);

        TextView logView = new TextView(activity);
        logView.setTypeface(Typeface.MONOSPACE);
        logView.setTextSize(11);
        logView.setTextColor(Color.parseColor("#CBD5E1"));
        logView.setTextIsSelectable(true);
        logView.setPadding(dp(activity, 12), dp(activity, 10), dp(activity, 12), dp(activity, 10));
        logView.setText(DebugLog.getAllText());
        scroll.addView(logView);

        LinearLayout.LayoutParams scrollLp = new LinearLayout.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT, dp(activity, 280));
        root.addView(scroll, scrollLp);
        scroll.post(() -> scroll.fullScroll(View.FOCUS_DOWN));

        // Live listener while dialog is open
        DebugLog.Listener listener = () -> {
            logView.setText(DebugLog.getAllText());
            scroll.post(() -> scroll.fullScroll(View.FOCUS_DOWN));
        };
        DebugLog.addListener(listener);

        // Action row
        LinearLayout actions = new LinearLayout(activity);
        actions.setOrientation(LinearLayout.HORIZONTAL);
        actions.setGravity(Gravity.CENTER_VERTICAL);
        LinearLayout.LayoutParams actLp = new LinearLayout.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT);
        actLp.topMargin = dp(activity, 12);
        root.addView(actions, actLp);

        Button copyBtn = pillBtn(activity, "Copy Logs", "#2563EB", Color.WHITE);
        copyBtn.setOnClickListener(v -> {
            String full = buildDeviceSummary(activity) + "\n\n" + DebugLog.getAllText();
            ClipboardManager cm = (ClipboardManager) activity.getSystemService(Context.CLIPBOARD_SERVICE);
            if (cm != null) {
                cm.setPrimaryClip(ClipData.newPlainText("MyConnect Diagnostics", full));
                Toast.makeText(activity, "Logs copied to clipboard", Toast.LENGTH_SHORT).show();
            }
        });
        actions.addView(copyBtn, weightLp(activity, 1f, dp(activity, 6)));

        Button clearBtn = pillBtn(activity, "Clear", "#1E293B", Color.parseColor("#CBD5E1"));
        clearBtn.setOnClickListener(v -> {
            DebugLog.clear();
            DebugLog.info("LOG", "Logs cleared by user");
        });
        actions.addView(clearBtn, weightLp(activity, 0.7f, dp(activity, 6)));

        Button testBtn = pillBtn(activity, "Test", "#0F766E", Color.WHITE);
        testBtn.setOnClickListener(v -> {
            if (onTestNow != null) onTestNow.run();
        });
        actions.addView(testBtn, weightLp(activity, 0.7f, 0));

        AlertDialog dialog = new AlertDialog.Builder(activity)
                .setView(root)
                .setNegativeButton("Close", null)
                .create();
        dialog.setOnDismissListener(d -> DebugLog.removeListener(listener));
        dialog.show();
    }

    private static String buildDeviceSummary(Context ctx) {
        return "Device: " + Build.MANUFACTURER + " " + Build.MODEL
                + " | Android " + Build.VERSION.RELEASE + " (SDK " + Build.VERSION.SDK_INT + ")"
                + "\nABI: " + TextUtils.join(", ", Build.SUPPORTED_ABIS)
                + " | Network: " + ApiClient.getNetworkLabel(ctx)
                + " | App: v2.1.0-p1";
    }

    private static Button pillBtn(Context ctx, String label, String bgHex, int textColor) {
        Button b = new Button(ctx);
        b.setText(label);
        b.setAllCaps(false);
        b.setTextColor(textColor);
        b.setTextSize(13);
        GradientDrawable bg = new GradientDrawable();
        bg.setColor(Color.parseColor(bgHex));
        bg.setCornerRadius(dp(ctx, 8));
        b.setBackground(bg);
        b.setPadding(dp(ctx, 8), dp(ctx, 10), dp(ctx, 8), dp(ctx, 10));
        b.setMinHeight(0);
        b.setMinimumHeight(0);
        return b;
    }

    private static LinearLayout.LayoutParams weightLp(Context ctx, float w, int rightMargin) {
        LinearLayout.LayoutParams lp = new LinearLayout.LayoutParams(
                0, ViewGroup.LayoutParams.WRAP_CONTENT, w);
        lp.rightMargin = rightMargin;
        return lp;
    }

    private static int dp(Context ctx, int v) {
        return Math.round(v * ctx.getResources().getDisplayMetrics().density);
    }
}
