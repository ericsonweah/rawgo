import { Controller, Model, Router, RadixRouter, Route, createStore } from '../../types/mvc.js';
import { RouteContext } from '../../types/router.js';

class Article extends Model { static endpoint = '/api/articles'; }
class HomeController extends Controller { async index(ctx: Parameters<Controller['authorize']>[0]) { return ctx.render('home'); } }
const radix = new RadixRouter();
radix.add('GET', '/articles/:id', () => null, { name: 'articles.show' });
radix.url('articles.show', { id: 1 });
const store = createStore({ profile: 'enterprise' });
store.param('article', (id: unknown) => Article.find(id));
const router = new Router(null, null, { mode: 'client' });
router.route(new Route('GET', '/', new HomeController().index));
new RouteContext({ url: '/', params: { id: '1' } }).param<string>('id');
void Article.find(1, { bodyFactory: () => ({ ok: true }) });
