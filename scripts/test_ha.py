"""Run in an isolated Home Assistant image, with this project at /work (read-only).

docker run --rm --network none --read-only --cap-drop=ALL \
  --tmpfs /config --tmpfs /tmp -v "$PWD:/work:ro" \
  --entrypoint python ghcr.io/home-assistant/home-assistant:stable /work/scripts/test_ha.py
"""
import asyncio
import json
from pathlib import Path
import yaml
from aiohttp import web, ClientSession
from homeassistant import bootstrap
from homeassistant.core import callback
from homeassistant.runner import RuntimeConfig


async def main():
    token = "Bearer " + "test-only-" * 8
    state = {"online": True, "discovery": {"listening": True},
             "active_call": None, "last_call": None, "control_backend_configured": True,
             "automatic_unlock": False}
    commands, notifications = [], []
    response_code = 200

    async def status(request):
        assert request.headers.get("Authorization") == token
        return web.json_response(state)

    async def control(request):
        assert request.headers.get("Authorization") == token
        assert request.content_type == "application/json"
        commands.append(await request.json())
        return web.json_response({"accepted": response_code == 200}, status=response_code)

    app = web.Application()
    app.router.add_get('/status', status)
    app.router.add_post('/control', control)
    runner = web.AppRunner(app)
    await runner.setup()
    await web.TCPSite(runner, '127.0.0.1', 18099).start()
    secrets = {"doorlink_status_url": "http://127.0.0.1:18099/status",
               "doorlink_control_url": "http://127.0.0.1:18099/control",
               "doorlink_authorization": token,
               "doorlink_front_station": "entrance@127.0.0.3:15061"}
    class Loader(yaml.SafeLoader):
        pass
    Loader.add_constructor('!secret', lambda loader, node: secrets[loader.construct_scalar(node)])
    conf = yaml.load(Path('/work/home-assistant/doorlink.yaml').read_text(), Loader=Loader)
    conf['rest'][0]['scan_interval'] = 1
    conf['homeassistant'] = {"name": "DoorLink isolated test", "latitude": 0,
                            "longitude": 0, "elevation": 0, "time_zone": "UTC",
                            "unit_system": "metric"}
    # Exercise the documented extra notification action with an in-memory receiver.
    conf['automation'][0]['actions'].append({"action": "notify.test_receiver", "data": {"message": "ring"}})
    Path('/config/configuration.yaml').write_text(json.dumps(conf))
    from homeassistant.components.rest import data as rest_data
    from homeassistant.components import rest_command
    from homeassistant.helpers import aiohttp_client
    from aiohttp.resolver import ThreadedResolver
    # Only literal loopback URLs are used; network-none has no mDNS interface.
    class LocalResolver(ThreadedResolver):
        async def real_close(self):
            await self.close()
    aiohttp_client._async_make_resolver = lambda hass: LocalResolver()
    try:
        from homeassistant.components.rest_command import services as command_services
    except ImportError:
        command_services = rest_command
    session = ClientSession()
    rest_data.async_get_clientsession = lambda *args, **kwargs: session
    rest_command.async_get_clientsession = lambda *args, **kwargs: session
    command_services.async_get_clientsession = lambda *args, **kwargs: session
    hass = await bootstrap.async_setup_hass(RuntimeConfig(config_dir='/config', skip_pip=True))
    assert hass

    @callback
    def notified(call):
        notifications.append(dict(call.data))
    hass.services.async_register('notify', 'test_receiver', notified)
    await hass.async_start()

    async def until(predicate):
        async with asyncio.timeout(20):
            while not predicate():
                await asyncio.sleep(.1)

    def value(entity):
        obj = hass.states.get(entity)
        return obj.state if obj else None

    try:
        await until(lambda: value('binary_sensor.doorlink_online') == 'on')
        assert value('binary_sensor.doorlink_ringing') == 'off'
        assert value('sensor.doorlink_last_call') == 'none'
        assert not notifications
        state.update(active_call={"call_id": "lab-call", "from": secrets['doorlink_front_station']},
                     last_call={"id": "synthetic-call-1", "from": secrets['doorlink_front_station']})
        await until(lambda: value('binary_sensor.doorlink_ringing') == 'on' and len(notifications) == 1)
        await asyncio.sleep(2)
        assert len(notifications) == 1, 'duplicate notification on repeated poll'
        for name in ['doorlink_unlock', 'doorlink_elevator_down', 'doorlink_hangup']:
            await hass.services.async_call('script', name, {}, blocking=True)
        assert [c['event'] for c in commands] == ['unlock', 'appoint', 'bye'], commands
        assert commands[0]['station'] == secrets['doorlink_front_station']
        assert commands[2]['call_id'] == 'lab-call'
        response_code = 502
        await hass.services.async_call('script', 'doorlink_elevator_down', {}, blocking=True)
        from homeassistant.components import persistent_notification
        notices = persistent_notification._async_get_or_create_notifications(hass)
        assert any(n['title'] == 'DoorLink 操作未确认' and '502' in n['message'] for n in notices.values()), notices
        assert len(commands) == 4, 'unexpected automatic retry'
        state['active_call'] = None
        await until(lambda: value('binary_sensor.doorlink_ringing') == 'off')
        # A short call completed between polls is still observed through last_call.
        state['last_call'] = {"id": "synthetic-call-2", "from": secrets['doorlink_front_station']}
        await until(lambda: len(notifications) == 2)
        state['discovery']['listening'] = False
        await until(lambda: value('binary_sensor.doorlink_online') == 'off')
        assert len(commands) == 4
        print('PASS HA package: sensors, ring deduplication, short call, 3 controls, failure notice, no retry; no real devices or notifications', flush=True)
    finally:
        await hass.async_stop()
        await session.close()
        await runner.cleanup()


asyncio.run(main())
