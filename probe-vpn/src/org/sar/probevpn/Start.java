package org.sar.probevpn;

import android.app.Activity;
import android.content.Intent;
import android.net.VpnService;
import android.os.Bundle;
import android.util.Log;

/**
 * am start -n org.sar.probe.vpn/org.sar.probevpn.Start --es routes 0.0.0.0/0 [--es allow pkg1,pkg2] | --ez stop true
 * The test grants the VPN permission with "appops set org.sar.probe.vpn ACTIVATE_VPN allow" so no dialog appears.
 */
public class Start extends Activity {
    @Override
    protected void onCreate(Bundle b) {
        super.onCreate(b);
        Intent prep = VpnService.prepare(this);
        if (prep != null) {
            Log.w(TestVpn.TAG, "VPN permission not granted (appops ACTIVATE_VPN)");
        } else {
            Intent i = new Intent(this, TestVpn.class);
            if (getIntent().getExtras() != null) i.putExtras(getIntent().getExtras());
            startService(i);
        }
        finish();
    }
}
