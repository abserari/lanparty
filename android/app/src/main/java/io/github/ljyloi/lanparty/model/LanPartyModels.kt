package io.github.ljyloi.lanparty.model

import org.json.JSONArray
import org.json.JSONObject

data class ConnectionConfig(
    val serverUrl: String = "",
    val groupSecret: String = "",
    val relayAddr: String = "",
    val roomCode: String = "",
    val roomPass: String = "",
    val playerName: String = "AndroidPad",
    val disableDirect: Boolean = false,
) {
    fun toGoJson(): String {
        val obj = JSONObject()
        obj.put("server_url", serverUrl.trim())
        obj.put("group_secret", groupSecret)
        if (relayAddr.isNotBlank()) {
            obj.put("relay_addr", relayAddr.trim())
        }
        obj.put("room_code", roomCode.trim())
        obj.put("room_pass", roomPass)
        obj.put("role", "guest")
        obj.put("player_name", playerName.trim().ifEmpty { "AndroidPad" })
        obj.put("disable_direct", disableDirect)
        return obj.toString()
    }
}

data class MemberUi(
    val peerId: String,
    val playerName: String,
    val role: String,
    val virtualIp: String,
    val online: Boolean,
    val isSelf: Boolean,
    val networkLabel: String,
    val pathKind: String,
    val pathTier: String,
    val pathAddr: String,
    val rttMs: Double,
    val hasRtt: Boolean,
    val jitterMs: Double,
    val txBps: Double,
    val rxBps: Double,
    val directPct: Int,
)

data class RoomSummaryUi(
    val roomCode: String,
    val title: String,
    val game: String,
    val hostName: String,
    val playerCount: Int,
    val maxPlayers: Int,
    val hasPassword: Boolean,
)

data class PingResultUi(
    val targetIp: String,
    val sent: Int,
    val received: Int,
    val lossPct: Double,
    val minMs: Double,
    val avgMs: Double,
    val maxMs: Double,
    val jitterMs: Double,
)

data class LogLineUi(
    val timestamp: String,
    val tag: String,
    val message: String,
)

data class VpnUiState(
    val running: Boolean = false,
    val signalingState: String = "disconnected",
    val roomCode: String = "",
    val virtualIp: String = "",
    val hostIp: String = "",
    val subnetCidr: String = "",
    val mtu: Int = 1280,
    val message: String = "未连接",
    val lastError: String = "",
    val hostPathKind: String = "",
    val hostPathTier: String = "",
    val hostRttMs: Double = 0.0,
    val hostHasRtt: Boolean = false,
    val members: List<MemberUi> = emptyList(),
    val logs: List<LogLineUi> = emptyList(),
)

object JsonParsers {
    fun parseSnapshot(obj: JSONObject, existingLogs: List<LogLineUi>): VpnUiState {
        val membersJson = obj.optJSONArray("members") ?: JSONArray()
        val members = buildList {
            for (i in 0 until membersJson.length()) {
                val m = membersJson.optJSONObject(i) ?: continue
                add(
                    MemberUi(
                        peerId = m.optString("peer_id"),
                        playerName = m.optString("player_name", "Player"),
                        role = m.optString("role", "guest"),
                        virtualIp = m.optString("virtual_ip"),
                        online = m.optBoolean("online", true),
                        isSelf = m.optBoolean("is_self", false),
                        networkLabel = m.optString("network_label"),
                        pathKind = m.optString("path_kind"),
                        pathTier = m.optString("path_tier"),
                        pathAddr = m.optString("path_addr"),
                        rttMs = m.optDouble("rtt_ms", 0.0),
                        hasRtt = m.optBoolean("has_rtt", false),
                        jitterMs = m.optDouble("jitter_ms", 0.0),
                        txBps = m.optDouble("tx_bps", 0.0),
                        rxBps = m.optDouble("rx_bps", 0.0),
                        directPct = m.optInt("direct_pct", -1),
                    )
                )
            }
        }
        return VpnUiState(
            running = obj.optBoolean("running", false),
            signalingState = obj.optString("signaling_state", "disconnected"),
            roomCode = obj.optString("room_code"),
            virtualIp = obj.optString("virtual_ip"),
            hostIp = obj.optString("host_ip"),
            subnetCidr = obj.optString("subnet_cidr"),
            mtu = obj.optInt("mtu", 1280),
            message = obj.optString("message", "未连接"),
            lastError = obj.optString("last_error"),
            hostPathKind = obj.optString("host_path_kind"),
            hostPathTier = obj.optString("host_path_tier"),
            hostRttMs = obj.optDouble("host_rtt_ms", 0.0),
            hostHasRtt = obj.optBoolean("host_has_rtt", false),
            members = members,
            logs = existingLogs,
        )
    }

    fun parseRoomList(rawJson: String): List<RoomSummaryUi> {
        val arr = JSONArray(rawJson)
        return buildList {
            for (i in 0 until arr.length()) {
                val o = arr.optJSONObject(i) ?: continue
                add(
                    RoomSummaryUi(
                        roomCode = o.optString("room_code"),
                        title = o.optString("title"),
                        game = o.optString("game"),
                        hostName = o.optString("host_name"),
                        playerCount = o.optInt("player_count", 0),
                        maxPlayers = o.optInt("max_players", 16),
                        hasPassword = o.optBoolean("has_password", false),
                    )
                )
            }
        }
    }

    fun parsePingResult(rawJson: String): PingResultUi {
        val o = JSONObject(rawJson)
        return PingResultUi(
            targetIp = o.optString("target_ip"),
            sent = o.optInt("sent", 0),
            received = o.optInt("received", 0),
            lossPct = o.optDouble("loss_pct", 0.0),
            minMs = o.optDouble("min_ms", 0.0),
            avgMs = o.optDouble("avg_ms", 0.0),
            maxMs = o.optDouble("max_ms", 0.0),
            jitterMs = o.optDouble("jitter_ms", 0.0),
        )
    }
}
