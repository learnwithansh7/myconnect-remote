package com.myconnect.remote;

import android.app.Notification;
import android.app.NotificationChannel;
import android.app.NotificationManager;
import android.app.PendingIntent;
import android.app.Service;
import android.content.Context;
import android.content.Intent;
import android.os.Build;
import android.os.IBinder;

public class MyConnectService extends Service {

    private static final String CHANNEL_ID = "myconnect_session";
    private static final int NOTIF_ID = 4201;

    private static final String ACTION_START = "com.myconnect.remote.START";
    private static final String ACTION_TOGGLE_PRIVACY = "com.myconnect.remote.PRIVACY";
    private static final String ACTION_DISCONNECT = "com.myconnect.remote.DISCONNECT";

    public static void startOrUpdate(Context ctx, String title, String subtitle, boolean privacyOn) {
        Intent i = new Intent(ctx, MyConnectService.class);
        i.setAction(ACTION_START);
        i.putExtra("title", title);
        i.putExtra("subtitle", subtitle);
        i.putExtra("privacy", privacyOn);
        try {
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
                ctx.startForegroundService(i);
            } else {
                ctx.startService(i);
            }
        } catch (Exception ignored) {
        }
    }

    public static void stop(Context ctx) {
        try {
            ctx.stopService(new Intent(ctx, MyConnectService.class));
        } catch (Exception ignored) {
        }
    }

    @Override
    public void onCreate() {
        super.onCreate();
        ensureChannel();
    }

    @Override
    public int onStartCommand(Intent intent, int flags, int startId) {
        String action = intent != null ? intent.getAction() : ACTION_START;

        if (ACTION_TOGGLE_PRIVACY.equals(action)) {
            MainActivity.dispatchRemoteAction(MainActivity.ACTION_PRIVACY);
            return START_STICKY;
        }
        if (ACTION_DISCONNECT.equals(action)) {
            MainActivity.dispatchRemoteAction(MainActivity.ACTION_DISCONNECT);
            stopForeground(true);
            stopSelf();
            return START_NOT_STICKY;
        }

        String title = intent != null ? intent.getStringExtra("title") : "MyConnect Active";
        String subtitle = intent != null ? intent.getStringExtra("subtitle") : "Tap to return to PC screen";
        boolean privacyOn = intent != null && intent.getBooleanExtra("privacy", false);

        Notification notif = buildNotification(
                title != null ? title : "MyConnect Active",
                subtitle != null ? subtitle : "Tap to return to PC screen",
                privacyOn
        );
        startForeground(NOTIF_ID, notif);
        return START_STICKY;
    }

    private Notification buildNotification(String title, String subtitle, boolean privacyOn) {
        int piFlags = PendingIntent.FLAG_UPDATE_CURRENT | PendingIntent.FLAG_IMMUTABLE;

        Intent openIntent = new Intent(this, MainActivity.class);
        openIntent.addFlags(Intent.FLAG_ACTIVITY_SINGLE_TOP | Intent.FLAG_ACTIVITY_NEW_TASK);
        PendingIntent openPi = PendingIntent.getActivity(this, 1, openIntent, piFlags);

        Intent privIntent = new Intent(this, MyConnectService.class);
        privIntent.setAction(ACTION_TOGGLE_PRIVACY);
        PendingIntent privPi = PendingIntent.getService(this, 2, privIntent, piFlags);

        Intent discIntent = new Intent(this, MyConnectService.class);
        discIntent.setAction(ACTION_DISCONNECT);
        PendingIntent discPi = PendingIntent.getService(this, 3, discIntent, piFlags);

        return new Notification.Builder(this, CHANNEL_ID)
                .setSmallIcon(R.drawable.ic_tile)
                .setContentTitle(title)
                .setContentText(subtitle)
                .setContentIntent(openPi)
                .setOngoing(true)
                .setOnlyAlertOnce(true)
                .addAction(new Notification.Action.Builder(null, privacyOn ? "Show PC" : "Privacy", privPi).build())
                .addAction(new Notification.Action.Builder(null, "Disconnect", discPi).build())
                .build();
    }

    private void ensureChannel() {
        NotificationManager nm = (NotificationManager) getSystemService(Context.NOTIFICATION_SERVICE);
        if (nm == null) return;
        NotificationChannel ch = new NotificationChannel(
                CHANNEL_ID, "MyConnect Session", NotificationManager.IMPORTANCE_LOW);
        ch.setDescription("Keeps your PC remote session ready with quick Privacy & Disconnect controls.");
        ch.setShowBadge(false);
        nm.createNotificationChannel(ch);
    }

    @Override
    public IBinder onBind(Intent intent) {
        return null;
    }
}
