package com.myconnect.remote;

import android.app.PendingIntent;
import android.content.ComponentName;
import android.content.Context;
import android.content.Intent;
import android.os.Build;
import android.service.quicksettings.Tile;
import android.service.quicksettings.TileService;

public class MyConnectTileService extends TileService {

    private static volatile boolean sConnected = false;

    public static void updateTile(Context ctx, boolean connected) {
        sConnected = connected;
        try {
            requestListeningState(ctx, new ComponentName(ctx, MyConnectTileService.class));
        } catch (Exception ignored) {
        }
    }

    @Override
    public void onStartListening() {
        super.onStartListening();
        Tile t = getQsTile();
        if (t == null) return;
        t.setState(sConnected ? Tile.STATE_ACTIVE : Tile.STATE_INACTIVE);
        t.setLabel("MyConnect");
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
            t.setSubtitle(sConnected ? "PC Live" : "Tap to Connect");
        }
        t.updateTile();
    }

    @Override
    public void onClick() {
        super.onClick();
        Intent i = new Intent(this, MainActivity.class);
        i.putExtra(MainActivity.EXTRA_ACTION, MainActivity.ACTION_AUTOCONNECT);
        i.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK | Intent.FLAG_ACTIVITY_SINGLE_TOP);
        if (Build.VERSION.SDK_INT >= 34) {
            PendingIntent pi = PendingIntent.getActivity(
                    this, 99, i, PendingIntent.FLAG_UPDATE_CURRENT | PendingIntent.FLAG_IMMUTABLE);
            startActivityAndCollapse(pi);
        } else {
            startActivityAndCollapse(i);
        }
    }
}
