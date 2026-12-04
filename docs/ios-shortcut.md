# Sending steps from an iPhone with Shortcuts

An iOS Shortcuts automation reads today's step count from Apple Health and
sends it to `POST /v1/ingest/steps` a few times a day. It needs no extra app.

Each run sends the day's running **total**, so runs are safe to repeat: a
missed or failed run is fixed by the next one, and sending the same total
twice changes nothing.

## Before you start

- **Healthbase must be reachable from your phone over HTTPS**, through your
  reverse proxy or a VPN such as Tailscale or WireGuard. Below,
  `https://health.example.com` stands for your address.
- **Create an ingest-only token for the phone.** Add an entry to
  `HEALTHBASE_TOKENS` in `deploy/.env` and restart:

  ```sh
  openssl rand -hex 32
  # HEALTHBASE_TOKENS=...;iphone:ingest:<secret>
  ```

  The secret is stored in plain text inside the shortcut, so give it only the
  `ingest` scope. A leaked shortcut can then report steps but never read your
  data or change goals.

## 1. Build the shortcut

In the Shortcuts app, tap **+** to create a shortcut, name it
"Send steps to Healthbase", and add these actions in order:

1. **Find Health Samples**
   - Type: **Steps**
   - Add the filter **Start Date** **is today**
   - Group By: **Day**

   Grouping by day gives the day's total. Summing ungrouped samples can count
   the same steps twice when both an iPhone and an Apple Watch record them.
2. **Get Item from List**: **First Item** (of the Health Samples).
3. **Get Details of Health Sample**: **Value** (of the Item from List).
4. **Format Date**
   - Date: **Current Date**
   - Date Format: **Custom**, format string `yyyy-MM-dd`
5. **Get Contents of URL**
   - URL: `https://health.example.com/v1/ingest/steps`
   - Method: **POST**
   - Headers: add `Authorization` with the value `Bearer <secret>`
   - Request Body: **JSON**, with these fields:

     | Key | Type | Value |
     | --- | --- | --- |
     | `date` | Text | the **Formatted Date** variable |
     | `steps` | **Number** | the **Value** variable |
     | `source` | Text | `apple_health` |
     | `mode` | Text | `total` |

   `steps` must be a **Number** field; a Text field sends `"7350"` in quotes,
   which is rejected.
6. Optional, while testing: **Show Result** (of Contents of URL).

Tap ▶ to run it once. The response looks like:

```json
{"date":"2026-12-03","source":"apple_health","mode":"total","source_steps":7350,"day_steps":7350,"duplicate":false}
```

Check that `source_steps` matches the step count the Health app shows for
today. If it is roughly double, the samples weren't grouped by day.

The request the shortcut sends is equivalent to:

```sh
curl -s -X POST https://health.example.com/v1/ingest/steps \
  -H "Authorization: Bearer <secret>" -H "Content-Type: application/json" \
  -d '{"date": "2026-12-03", "steps": 7350, "source": "apple_health", "mode": "total"}'
```

## 2. Run it automatically

In Shortcuts, open the **Automation** tab and tap **+**:

1. Choose **Time of Day**, pick a time, and set **Repeat: Daily**.
2. Choose **Run Immediately**, so it runs without asking. On iOS versions
   before 17, turn off **Ask Before Running** instead.
3. Add the action **Run Shortcut** with "Send steps to Healthbase".

iOS has no hourly trigger, so create several time-of-day automations, for
example 09:00, 12:00, 15:00, 18:00 and 21:30. Put the last one shortly before
your `day_end_hour` (22:00 by default) so the evening's steps are included.
Other triggers work too, such as **Charger: is connected**, or **App: is
closed** for an app you open often.

## Good to know

- **Locked phone.** iOS protects Health data while the phone is locked, so a
  run that happens while it's locked may fail to read steps. Nothing breaks:
  the next run sends the full total.
- **Late steps.** Steps taken after the day's last run are never sent, since
  the next morning's runs report the new day. Only history is affected, never
  today's status. If that matters to you, add a run at 23:55.
- **No steps yet.** Early in the morning there may be no samples. The request
  is then rejected (`422`) and nothing is stored.
- **Time zones.** The shortcut sends the phone's own date. When you travel
  ahead of your configured time zone, Healthbase accepts dates up to one day
  ahead of its own "today".
- **Debugging.** Every ingest request is kept in the `ingest_log` table for 30
  days, including rejected ones, together with the response. A `422` response
  names the field that was wrong, for example `body.steps`.
